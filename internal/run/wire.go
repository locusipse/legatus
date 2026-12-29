package run

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// The daemon protocol: frames of a 4-byte big-endian length and one JSON
// object, a hello, then requests answered by responses and streams.

// maxFrame is the largest frame a daemon can be configured to send.
const maxFrame = 64 << 20

// callWait is how long one request may take.
const callWait = 20 * time.Second

// message is any frame the daemon sends.
type message struct {
	Type   string          `json:"type"`
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *apiError       `json:"error"`
	Data   json.RawMessage `json:"data"`
	Reason string          `json:"reason"`
	Ops    []string        `json:"ops"`
	Server string
	// A connection error frame carries these at the top.
	Code    string `json:"code"`
	Message string `json:"message"`
}

// apiError is a refusal the daemon answered with.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details struct {
		Reason string `json:"reason"`
	} `json:"details"`
}

func (e *apiError) Error() string { return e.Message }

// errQuiet means no frame came before the deadline.
var errQuiet = errors.New("nothing to read")

type conn struct {
	c      net.Conn
	buf    []byte
	next   uint64
	ops    []string
	server string // the version the daemon says it is
}

// dial connects and says hello as the person at their own terminal.
func dial(ctx context.Context, socket, client string) (*conn, error) {
	d := net.Dialer{Timeout: callWait}
	nc, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	c := &conn{c: nc}
	err = c.write(map[string]any{"type": "hello", "protocols": []int{1}, "client": client, "scope": "local"})
	var m message
	if err == nil {
		m, err = c.read(ctx, time.Now().Add(callWait))
	}
	if err == nil && m.Type != "welcome" {
		err = fmt.Errorf("the daemon refused the connection: %s", m.Message)
	}
	if err != nil {
		nc.Close()
		return nil, err
	}
	c.ops, c.server = m.Ops, m.Server
	return c, nil
}

func (c *conn) Close() error { return c.c.Close() }

func (c *conn) write(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(body)), uint32(len(body)))
	if err := c.c.SetWriteDeadline(time.Now().Add(callWait)); err != nil {
		return err
	}
	_, err = c.c.Write(append(frame, body...))
	return err
}

// request sends one request and returns its id.
func (c *conn) request(op string, args any) (uint64, error) {
	c.next++
	return c.next, c.write(map[string]any{"type": "request", "id": c.next, "op": op, "args": args})
}

// read returns the next frame. At the deadline it returns errQuiet and keeps
// what it has read of a frame.
func (c *conn) read(ctx context.Context, deadline time.Time) (message, error) {
	var m message
	if err := c.c.SetReadDeadline(deadline); err != nil {
		return m, err
	}
	// Set after the deadline, so a cancelled context always wins.
	stop := context.AfterFunc(ctx, func() { _ = c.c.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	for {
		if len(c.buf) >= 4 {
			n := int(binary.BigEndian.Uint32(c.buf))
			if n > maxFrame {
				return m, errors.New("the daemon sent an oversized frame")
			}
			if len(c.buf) >= 4+n {
				err := json.Unmarshal(c.buf[4:4+n], &m)
				c.buf = c.buf[4+n:]
				if err == nil && m.Type == "error" {
					err = fmt.Errorf("the daemon closed the connection: %s", m.Message)
				}
				return m, err
			}
		}
		if err := ctx.Err(); err != nil {
			return m, err
		}
		chunk := make([]byte, 32<<10)
		n, err := c.c.Read(chunk)
		c.buf = append(c.buf, chunk[:n]...)
		switch {
		case ctx.Err() != nil:
			return m, ctx.Err()
		case errors.Is(err, os.ErrDeadlineExceeded):
			return m, errQuiet
		case err != nil && n == 0:
			if errors.Is(err, io.EOF) {
				err = errors.New("the daemon closed the connection")
			}
			return m, err
		}
	}
}

// call sends a request and reads until its response, passing every other
// frame to other. A refusal is an *apiError.
func (c *conn) call(ctx context.Context, op string, args any, other func(message)) (json.RawMessage, error) {
	id, err := c.request(op, args)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(callWait)
	for {
		m, err := c.read(ctx, deadline)
		if errors.Is(err, errQuiet) {
			return nil, fmt.Errorf("the daemon did not answer %s", op)
		}
		if err != nil {
			return nil, err
		}
		if m.Type == "response" && m.ID == id {
			if m.Error != nil {
				return nil, m.Error
			}
			return m.Result, nil
		}
		if other != nil {
			other(m)
		}
	}
}
