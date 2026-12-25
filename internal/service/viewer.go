package service

// A viewer started with CTRN_CONTROL set listens on that socket and answers
// two lines: "status" with its process ID, uptime and time left, and
// "stop <its own process ID>" by shutting down.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// socketMax is the longest path of a unix socket on macOS.
const socketMax = 103

var viewerSocket = regexp.MustCompile(`^([efp])([0-9]{1,10})\.sock$`)

// Viewer prefixes: a launcher names a socket <prefix><its process ID>.sock.
const (
	ExplorerPrefix = "e"
	FormaPrefix    = "f"
	PlanarPrefix   = "p"
)

// SocketsFit says whether a viewer's socket in dir is short enough to open.
func SocketsFit(dir string) bool {
	return len(filepath.Join(dir, "e4194304.sock")) <= socketMax
}

type viewerStatus struct {
	PID       int    `json:"pid"`
	Remaining *int64 `json:"retires_in_ms"`
	// URL is where the page is, when the viewer says.
	URL string `json:"url"`
}

// pageURL is the only address that is shown: a port of this machine.
var pageURL = regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]{1,5}/$`)

// ask sends one line to a control socket and reads the answer, which must
// name the process expected.
func ask(path, line string, pid int, wait time.Duration) (viewerStatus, error) {
	var s viewerStatus
	info, err := os.Lstat(path)
	if err != nil {
		return s, err
	}
	if info.Mode()&fs.ModeSocket == 0 {
		return s, errors.New("not a socket")
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return s, err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(wait)); err != nil {
		return s, err
	}
	if _, err := fmt.Fprintln(c, line); err != nil {
		return s, err
	}
	if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&s); err != nil {
		return s, err
	}
	if s.PID != pid || s.Remaining == nil {
		return s, errors.New("the answer does not match the process expected")
	}
	return s, nil
}

// gone reports an error that means nothing listens on the socket.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

// viewer describes the server behind a control socket.
func viewer(name, tool, path string, pid int) (Service, error) {
	s, err := ask(path, "status", pid, 3*time.Second)
	if err != nil {
		return Service{}, err
	}
	state := "idle"
	switch ms := *s.Remaining; {
	case ms == -1:
		state = "active"
	case ms == -2:
		state = "no timeout"
	case ms >= 0:
		state = "idle, exits in " + (time.Duration(ms) * time.Millisecond).Round(time.Second).String()
	}
	if pageURL.MatchString(s.URL) {
		state += ", " + s.URL
	}
	return Service{Tool: tool, Name: name, PID: pid, State: state, stop: func(context.Context) error {
		if _, err := ask(path, "stop "+strconv.Itoa(pid), pid, 10*time.Second); err != nil {
			return err
		}
		// The answer comes before the process has let go of its socket.
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			if _, err := ask(path, "status", pid, time.Second); err != nil {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("it answered the stop and is still there")
			}
		}
	}}, nil
}

// viewers returns the viewers started through this install's launchers.
func (s Set) viewers() ([]Service, error) {
	if s.Viewers == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.Viewers)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Service
	for _, e := range entries {
		m := viewerSocket.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		name, tool := "Forma viewer", "forma"
		switch m[1] {
		case ExplorerPrefix:
			name, tool = "Centurion Explorer", "centurion"
		case PlanarPrefix:
			name, tool = "Planar Explorer", "planar"
		}
		v, err := viewer(name, tool, filepath.Join(s.Viewers, e.Name()), pid)
		switch {
		case gone(err):
			continue
		case err != nil:
			v = Service{Tool: tool, Name: name, PID: pid, State: "unverified: " + err.Error()}
		}
		out = append(out, v)
	}
	return out, nil
}

// removeStale removes sockets whose process has ended without removing them.
// Signal 0 asks whether a process ID is in use and sends nothing.
func (s Set) removeStale() {
	entries, err := os.ReadDir(s.Viewers)
	if err != nil {
		return
	}
	for _, e := range entries {
		m := viewerSocket.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[2])
		if err == nil && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			os.Remove(filepath.Join(s.Viewers, e.Name()))
		}
	}
}

// sessions returns the viewers ctrn recorded in dir: <port>.json holding
// their name and process ID, with the control socket in control/<port>.sock,
// or in c/<port> where that path is too long.
func sessions(dir string) ([]Service, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Service
	for _, e := range entries {
		text, ok := strings.CutSuffix(e.Name(), ".json")
		port, err := strconv.Atoi(text)
		if !ok || err != nil || port <= 0 || port > 65535 || !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var s struct {
			Name string
			PID  int
		}
		if json.Unmarshal(data, &s) != nil {
			s.Name, s.PID = "", 0
		}
		tool, name := "centurion", "Centurion Explorer"
		if s.Name == "Forma" {
			tool, name = "forma", "Forma viewer"
		}
		control := filepath.Join(dir, "control", text+".sock")
		if len(control) > socketMax {
			control = filepath.Join(dir, "c", text)
		}
		if s.PID > 1 {
			if v, err := viewer(name, tool, control, s.PID); err == nil {
				out = append(out, v)
				continue
			}
		}
		// No verified answer. A record outlives its server, and its process ID
		// may be another program's by now, so only a listener on the port
		// makes it a server that may still run.
		if s.PID > 1 && errors.Is(syscall.Kill(s.PID, 0), syscall.ESRCH) {
			continue // signal 0 sends nothing; the process has ended
		}
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", text), time.Second)
		if err != nil {
			continue
		}
		c.Close()
		out = append(out, Service{Tool: tool, Name: name + " on port " + text,
			State: "unverified: something listens on port " + text + " and it does not answer on its control socket; stop it where you started it"})
	}
	return out, nil
}
