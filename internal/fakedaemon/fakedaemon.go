// Package fakedaemon stands in for Centurion's daemon in tests. It speaks the
// daemon protocol and keeps to the run contract: starts are idempotent by
// their request key, events have sequences a follow resumes from, a gate is
// answered once, and a repeated answer is replayed. It runs no workflow: a
// test says what happens.
package fakedaemon

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"time"
)

// Gate is a pending gate.
type Gate struct {
	ID      string
	Kind    string // question, approval or one a client does not know
	Prompt  string
	Choices []string
}

// Answer is an answer a gate accepted.
type Answer struct {
	Gate, Answer, Decision, Reason, Key string
}

type gate struct {
	Gate
	run    string
	answer *Answer
}

type run struct {
	id, parent, bundle, status string
	input, result, failure     json.RawMessage
	events                     []event
	gates                      []*gate
	turns                      []turn
	created                    time.Time
}

// turn is a model turn that runs now.
type turn struct {
	Run    string `json:"run_id"`
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
	Start  int    `json:"started_at_ms"`
}

type event struct {
	Sequence int     `json:"sequence"`
	Type     string  `json:"type"`
	Command  *string `json:"command_key"`
	Activity string  `json:"activity_id,omitempty"`
	At       string  `json:"at,omitempty"`
}

type follow struct {
	c     *client
	id    uint64
	run   string
	after int
}

type client struct {
	c  net.Conn
	mu sync.Mutex // one frame at a time
}

// Daemon is one stand-in.
type Daemon struct {
	Socket string

	mu      sync.Mutex
	l       net.Listener
	clients map[*client]bool
	follows []*follow
	runs    map[string]*run
	keys    map[string]string // run id by start key
	order   []string
	// Calls counts the requests by operation.
	calls map[string]int
	// Keys are the request keys of every answer sent, in order.
	answerKeys []string
	answered   []Answer
	holds      int
	started    int // turns so far
	// Without names operations the welcome leaves out.
	without []string
	// server is the version the welcome names.
	server    string
	retired   []string
	undefined bool
	// pools are what pool.list answers.
	pools []any
	// loseReplies drops the connection instead of answering this many answers.
	loseReplies int
	// OnStart runs after a new run is made, OnAnswer after a gate accepts an
	// answer; both with the lock free.
	OnStart  func(id string)
	OnAnswer func(run string, a Answer)
}

// New starts a stand-in on socket, and stops it when the test does.
func New(t testing.TB, socket string) *Daemon {
	t.Helper()
	d := &Daemon{Socket: socket, clients: map[*client]bool{}, runs: map[string]*run{}, keys: map[string]string{}, calls: map[string]int{}}
	if err := d.Up(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Down)
	return d
}

// Up listens again after Down; the runs are kept, as a restarted daemon does.
func (d *Daemon) Up() error {
	_ = os.Remove(d.Socket)
	l, err := net.Listen("unix", d.Socket)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.l = l
	d.mu.Unlock()
	go d.accept(l)
	return nil
}

// Down closes the listener and every connection.
func (d *Daemon) Down() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.l != nil {
		d.l.Close()
		d.l = nil
	}
	d.drop()
}

// Stopping ends every followed stream as a daemon that is stopped does.
func (d *Daemon) Stopping() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, f := range d.follows {
		f.c.send(map[string]any{"type": "end", "id": f.id, "reason": "shutdown"})
	}
}

// Drop closes every connection.
func (d *Daemon) Drop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drop()
}

func (d *Daemon) drop() {
	for c := range d.clients {
		c.c.Close()
	}
	d.clients, d.follows, d.holds = map[*client]bool{}, nil, 0
}

// Script sets OnStart and OnAnswer of a stand-in that already listens.
func (d *Daemon) Script(start func(id string), answer func(run string, a Answer)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.OnStart, d.OnAnswer = start, answer
}

// LoseReplies makes the next n accepted answers go unanswered.
func (d *Daemon) LoseReplies(n int) { d.mu.Lock(); d.loseReplies = n; d.mu.Unlock() }

// Pools sets what pool.list answers: each pool as the daemon names it.
func (d *Daemon) Pools(pools ...any) { d.mu.Lock(); d.pools = pools; d.mu.Unlock() }

// Server is the version the welcome names.
func (d *Daemon) Server(name string) { d.mu.Lock(); d.server = name; d.mu.Unlock() }

// Without leaves operations out of the welcome.
func (d *Daemon) Without(ops ...string) { d.mu.Lock(); d.without = ops; d.mu.Unlock() }

// Retire leaves a bundle out of bundle.list, as retiring its versions does.
func (d *Daemon) Retire(bundle string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.retired = append(d.retired, bundle)
}

// Undefined makes bundle.list name no definition, as an older daemon does.
func (d *Daemon) Undefined() { d.mu.Lock(); d.undefined = true; d.mu.Unlock() }

// Calls returns how often op was asked for.
func (d *Daemon) Calls(op string) int { d.mu.Lock(); defer d.mu.Unlock(); return d.calls[op] }

// Holds returns how many holds the open connections have.
func (d *Daemon) Holds() int { d.mu.Lock(); defer d.mu.Unlock(); return d.holds }

// Runs returns the ids of the runs, oldest first.
func (d *Daemon) Runs() []string { d.mu.Lock(); defer d.mu.Unlock(); return slices.Clone(d.order) }

// Answers returns the accepted answers, and AnswerKeys the key of every
// answer sent.
func (d *Daemon) Answers() []Answer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.answered)
}
func (d *Daemon) AnswerKeys() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.answerKeys)
}

// Input returns what the run was started with.
func (d *Daemon) Input(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return string(d.runs[id].input)
}

// Make makes a run of a bundle with an input, started at created; a child of
// parent when that is not "".
func (d *Daemon) Make(id, parent, bundle, input string, created time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.add(id, parent, bundle, json.RawMessage(input))
	d.runs[id].created = created
}

// Add makes a run, a child of parent when that is not "".
func (d *Daemon) Add(id, parent string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.add(id, parent, "", nil)
	if parent != "" {
		d.event(parent, "children.requested", "")
	}
}

func (d *Daemon) add(id, parent, bundle string, input json.RawMessage) {
	d.runs[id] = &run{id: id, parent: parent, bundle: bundle, status: "running", input: input, created: time.Now()}
	d.order = append(d.order, id)
}

func (d *Daemon) event(id, kind, key string) {
	d.record(id, event{Type: kind}, key)
}

func (d *Daemon) record(id string, e event, key string) {
	r := d.runs[id]
	e.Sequence = len(r.events) + 1
	if key != "" {
		e.Command = &key
	}
	r.events = append(r.events, e)
	for _, f := range d.follows {
		if f.run == id && e.Sequence > f.after {
			f.after = e.Sequence
			f.c.send(map[string]any{"type": "event", "id": f.id, "data": e})
		}
	}
}

// Activity records an event of one activity of the run, made at the time given.
func (d *Daemon) Activity(id, kind, key, activity string, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.record(id, event{Type: kind, Activity: activity, At: at.UTC().Format("2006-01-02T15:04:05.000Z")}, key)
}

// Step records an event of the run that names a step.
func (d *Daemon) Step(id, key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.event(id, "activity.completed", key)
}

// Turn starts a model turn of the run, the only one it has: one that runs ends.
func (d *Daemon) Turn(id, vendor, model string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.started++
	d.runs[id].turns = []turn{{id, vendor, model, d.started}}
}

// TurnDone ends the turn of the run.
func (d *Daemon) TurnDone(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runs[id].turns = nil
}

// Gets returns how often the run was read.
func (d *Daemon) Gets(id string) int { return d.Calls("centurion.run.get " + id) }

// Open opens a gate of the run.
func (d *Daemon) Open(id string, g Gate) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runs[id].gates = append(d.runs[id].gates, &gate{Gate: g, run: id})
	d.runs[id].status = "waiting_user"
	d.event(id, "interaction.requested", g.ID)
}

// Settle answers a gate as somebody else did.
func (d *Daemon) Settle(gateID, answer string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if g := d.gate(gateID); g != nil {
		g.answer = &Answer{Gate: gateID, Answer: answer}
		d.runs[g.run].status = "running"
		d.event(g.run, "interaction.answered", gateID)
	}
}

// End ends the run: completed with result, failed with failure, cancelled.
func (d *Daemon) End(id, status, value string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.end(id, status, value)
}

// Complete ends the run with value as its result, as a workflow that completes
// without finishing gives it.
func (d *Daemon) Complete(id, value string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runs[id].status, d.runs[id].result = "completed", json.RawMessage(value)
	d.event(id, "workflow.completed", "")
}

func (d *Daemon) end(id, status, value string) {
	r := d.runs[id]
	r.status = status
	switch status {
	case "completed":
		r.result = json.RawMessage(`{"result":` + value + `,"logs":[],"phase":0}`)
	case "failed":
		r.failure = json.RawMessage(value)
	}
	d.event(id, "workflow."+status, "")
}

func (d *Daemon) gate(id string) *gate {
	for _, r := range d.runs {
		for _, g := range r.gates {
			if g.ID == id {
				return g
			}
		}
	}
	return nil
}

func ended(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

func (c *client) send(v any) {
	body, _ := json.Marshal(v)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.c.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...))
}

func receive(r io.Reader, v any) error {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return err
	}
	body := make([]byte, binary.BigEndian.Uint32(size[:]))
	if _, err := io.ReadFull(r, body); err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

func (d *Daemon) accept(l net.Listener) {
	for {
		nc, err := l.Accept()
		if err != nil {
			return
		}
		go d.serve(&client{c: nc})
	}
}

var ops = []string{"run.start_bundle", "run.follow", "run.cancel", "run.list", "bundle.list", "daemon.hold", "centurion.run.get", "centurion.gate.answer", "pool.list"}

func (d *Daemon) serve(c *client) {
	defer c.c.Close()
	var hello struct {
		Type, Scope string
	}
	if receive(c.c, &hello) != nil || hello.Type != "hello" || hello.Scope != "local" {
		return
	}
	d.mu.Lock()
	d.clients[c] = true
	offered := slices.DeleteFunc(slices.Clone(ops), func(op string) bool { return slices.Contains(d.without, op) })
	server := d.server
	d.mu.Unlock()
	c.send(map[string]any{"type": "welcome", "protocol": 1, "ops": offered, "server": server})
	held := 0
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.clients[c] {
			delete(d.clients, c)
			d.holds -= held
			d.follows = slices.DeleteFunc(d.follows, func(f *follow) bool { return f.c == c })
		}
	}()
	for {
		var req struct {
			ID   uint64
			Op   string
			Args struct {
				Bundle   string          `json:"bundle"`
				Input    json.RawMessage `json:"input"`
				Key      string          `json:"request_key"`
				Run      string          `json:"run_id"`
				After    int             `json:"after_sequence"`
				Target   string          `json:"target"`
				Answer   string          `json:"answer"`
				Decision string          `json:"decision"`
				Reason   string          `json:"reason"`
				Status   string          `json:"status"`
				Limit    int             `json:"limit"`
				Cursor   string          `json:"after"`
			}
		}
		if receive(c.c, &req) != nil {
			return
		}
		a := req.Args
		reply := func(result any) { c.send(map[string]any{"type": "response", "id": req.ID, "result": result}) }
		refuse := func(code, reason string) {
			c.send(map[string]any{"type": "response", "id": req.ID, "error": map[string]any{
				"code": code, "message": code + " " + reason, "details": map[string]string{"reason": reason}}})
		}
		d.mu.Lock()
		d.calls[req.Op]++
		var after func()
		switch req.Op {
		case "daemon.hold":
			d.holds++
			held++
			reply(map[string]string{"hold_id": fmt.Sprint("hold-", d.holds)})
		case "run.start_bundle":
			id, ok := d.keys[a.Key]
			if !ok {
				id = fmt.Sprintf("run-%d", len(d.order)+1)
				d.keys[a.Key] = id
				d.add(id, "", a.Bundle, a.Input)
				if start := d.OnStart; start != nil {
					after = func() { start(id) }
				}
			} else if string(d.runs[id].input) != string(a.Input) {
				refuse("conflict", "record_conflict")
				break
			}
			reply(map[string]any{"run": map[string]string{"id": id}})
		case "centurion.run.get":
			d.calls[req.Op+" "+a.Run]++
			if r := d.runs[a.Run]; r != nil {
				reply(d.view(r))
			} else {
				refuse("not_found", "")
			}
		case "bundle.list":
			reply(d.bundles())
		case "pool.list":
			reply(map[string]any{"pools": append([]any{}, d.pools...)})
		case "run.list":
			if a.Status != "live" && a.Status != "completed" {
				refuse("invalid", "status")
				break
			}
			reply(d.list(a.Status, a.Cursor, a.Limit))
		case "run.follow":
			r := d.runs[a.Run]
			if r == nil {
				refuse("not_found", "")
				break
			}
			f := &follow{c: c, id: req.ID, run: a.Run, after: a.After}
			for _, e := range r.events {
				if e.Sequence > f.after {
					f.after = e.Sequence
					c.send(map[string]any{"type": "event", "id": req.ID, "data": e})
				}
			}
			d.follows = append(d.follows, f)
		case "run.cancel":
			if r := d.runs[a.Run]; r != nil && !ended(r.status) {
				d.end(a.Run, "cancelled", "")
				reply(map[string]any{"run": map[string]string{"id": a.Run}})
			} else {
				refuse("not_found", "")
			}
		case "centurion.gate.answer":
			d.answerKeys = append(d.answerKeys, a.Key)
			g := d.gate(a.Target)
			got := Answer{Gate: a.Target, Answer: a.Answer, Decision: a.Decision, Reason: a.Reason, Key: a.Key}
			switch {
			case g == nil:
				refuse("invalid", "not_a_gate")
			case g.answer != nil && *g.answer == got:
				reply(map[string]string{"outcome": "replayed"})
			case g.answer != nil:
				refuse("conflict", "already_answered")
			case ended(d.runs[g.run].status):
				refuse("conflict", "run_ended")
			case (g.Kind == "question") != (a.Decision == ""):
				refuse("invalid", "wrong_kind")
			default:
				g.answer = &got
				d.answered = append(d.answered, got)
				d.runs[g.run].status = "running"
				if d.loseReplies > 0 {
					d.loseReplies--
					c.c.Close()
				} else {
					reply(map[string]string{"outcome": "answered"})
				}
				d.event(g.run, "interaction.answered", g.ID)
				if on := d.OnAnswer; on != nil {
					after = func() { on(g.run, got) }
				}
			}
		default:
			refuse("unsupported", "")
		}
		d.mu.Unlock()
		if after != nil {
			after()
		}
	}
}

// view is centurion.run.v1 for r and its children.
func (d *Daemon) view(r *run) map[string]any {
	runs, gates := []map[string]any{}, []map[string]any{}
	tree := []string{r.id}
	for _, id := range d.order {
		if slices.Contains(tree, d.runs[id].parent) {
			tree = append(tree, id)
		}
	}
	turns := []turn{}
	var step any
	// A step is answered for a run of a run only: what a test reads of the run
	// it follows is what its events said.
	for _, e := range r.events {
		if r.parent != "" && e.Command != nil {
			step = map[string]string{"key": *e.Command, "event": e.Type}
		}
	}
	for _, id := range tree {
		x := d.runs[id]
		turns = append(turns, x.turns...)
		runs = append(runs, map[string]any{"run_id": id, "status": x.status, "last_event_sequence": len(x.events)})
		for _, g := range x.gates {
			if g.answer == nil && !ended(x.status) {
				gates = append(gates, map[string]any{"interaction_id": g.ID, "run_id": id, "kind": g.Kind,
					"prompt": g.Prompt, "choices": g.Choices, "may_answer": true})
			}
		}
	}
	return map[string]any{"format": "centurion.run.v1", "run_id": r.id, "status": r.status, "ended": ended(r.status),
		"last_event_sequence": len(r.events), "step": step, "turns": turns, "result": r.result, "error": r.failure,
		"runs": runs, "gates": gates}
}

// bundles is what bundle.list answers: a bundle for each that a run was made
// of, its definition "def-" and its name.
func (d *Daemon) bundles() map[string]any {
	out, seen := []map[string]any{}, map[string]bool{}
	for _, id := range d.order {
		if name := d.runs[id].bundle; !seen[name] && !slices.Contains(d.retired, name) {
			seen[name] = true
			b := map[string]any{"name": name, "version": 1}
			if !d.undefined {
				b["definition_id"] = "def-" + name
			}
			out = append(out, b)
		}
	}
	return map[string]any{"bundles": out}
}

// list is what run.list answers for the runs that have not ended, or those
// that completed, the newest first: those after the run after, at most limit of
// them.
func (d *Daemon) list(status, after string, limit int) map[string]any {
	live := []string{}
	for _, id := range d.order {
		if status == "live" && !ended(d.runs[id].status) || d.runs[id].status == status {
			live = append(live, id)
		}
	}
	if status != "live" {
		slices.Reverse(live)
	}
	live = live[slices.Index(live, after)+1:]
	var next any
	if limit > 0 && len(live) > limit {
		live = live[:limit]
		next = live[limit-1]
	}
	runs := []map[string]any{}
	for _, id := range live {
		r, root := d.runs[id], id
		for d.runs[root].parent != "" {
			root = d.runs[root].parent
		}
		runs = append(runs, map[string]any{"id": id, "definition_id": "def-" + r.bundle, "root_run_id": root,
			"status": r.status, "input": r.input, "result": r.result, "created_at": r.created.UTC().Format(time.RFC3339Nano)})
	}
	return map[string]any{"runs": runs, "next": next}
}
