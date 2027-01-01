package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	etui "github.com/locusipse/etui-go"
	"github.com/locusipse/legatus/internal/tool"
)

// How often a followed run is read again with no event, which is how model
// turns are seen; the least time between two reads; how long an ended run's
// last events are waited for.
var (
	readEvery = time.Second
	readGap   = 100 * time.Millisecond
	drainWait = 3 * time.Second
)

// maxFollows keeps the streams of one connection under the daemon's limit of
// open requests.
const maxFollows = 60

// View words one kind of work for the person. Every field is optional.
type View struct {
	// Step says what a step key stands for; "" shows nothing.
	Step func(key string) string
	// Working names what a model turn works on, by the key of its run's
	// latest step; "" names nothing. Nil leaves every model unnamed.
	Working func(key string) string
	// Command names the command an activity runs, by its step key; "" when it
	// runs none. Nil says no command.
	Command func(key string) string
	// Stop is the command that ends this work, said when Centurion was stopped
	// under it; "" is lgs follow --stop with the run.
	Stop string
	// Result words what the work returned.
	Result func(value json.RawMessage) string
	// Failure words why it failed.
	Failure func(failure json.RawMessage) string
}

// state is a run as centurion.run.get answers it.
type state struct {
	Status string `json:"status"`
	Ended  bool   `json:"ended"`
	Last   uint64 `json:"last_event_sequence"`
	Step   *struct {
		Key string `json:"key"`
	} `json:"step"`
	Turns  []turn          `json:"turns"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	Runs   []struct {
		ID string `json:"run_id"`
	} `json:"runs"`
	Gates []struct {
		ID      string   `json:"interaction_id"`
		Kind    string   `json:"kind"`
		Prompt  string   `json:"prompt"`
		Choices []string `json:"choices"`
	} `json:"gates"`
}

// turn is a model turn that runs now, in the run or one under it.
type turn struct {
	Run     string `json:"run_id"`
	Started int64  `json:"started_at_ms"`
	Vendor  string `json:"vendor"`
	Model   string `json:"model"`
}

// turnID is what tells one turn from another: a run takes one at a time.
type turnID struct {
	run     string
	started int64
}

// source is one run as the run screen sees it. It keeps every event it has
// made, so that a new stream goes on where the last one broke: from the
// daemon it follows each run after the last sequence seen.
type source struct {
	d     *daemon
	run   string
	view  View
	nonce string // makes this program's request keys its own

	mu       sync.Mutex
	events   []etui.Event
	cursor   map[string]uint64
	prompt   map[string]bool // true while open
	state    etui.State
	step     string
	commands []command
	turns    string
	names    map[turnID]string // what each turn asked about works on
	// A person stopped the daemon under a run that had not ended: none is
	// started.
	stopped bool
	over    bool   // the final event is made
	waits   string // what was last said of the slots steps wait for
}

func newSource(d *daemon, runID string, view View) *source {
	return &source{d: d, run: runID, view: view, nonce: newKey(), cursor: map[string]uint64{}, names: map[turnID]string{}, prompt: map[string]bool{}}
}

func (s *source) emit(e etui.Event) {
	e.Seq = uint64(len(s.events) + 1)
	s.events = append(s.events, e)
}

func (s *source) at(seq uint64) (etui.Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq < uint64(len(s.events)) {
		return s.events[seq], true
	}
	return etui.Event{}, false
}

func (s *source) stepped(key string) {
	if s.view.Step == nil {
		return
	}
	if name := s.view.Step(key); name != "" && name != s.step {
		s.step = name
		s.emit(etui.Event{Step: name})
	}
}

// stop notes that the daemon stops, and says whether the run had not ended.
func (s *source) stop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = !s.over
	if s.stopped {
		first := "Centurion was stopped: it is not started again"
		if s.asking() {
			first = "Centurion was stopped; " + answerStarts
		}
		s.emit(etui.Event{Progress: first})
		for _, line := range s.afterStop() {
			s.emit(etui.Event{Progress: line})
		}
	}
	return s.stopped
}

// answerStarts is said of a stop at a question, where the screen has room for
// one short line: an answer starts the daemon.
const answerStarts = "an answer starts it again"

// asking says whether a question is open. s.mu is held.
func (s *source) asking() bool {
	return slices.Contains(slices.Collect(maps.Values(s.prompt)), true)
}

// A command is one of a run that is scheduled and not over: it runs since when,
// or waits for a slot and does not run yet.
type command struct {
	run, id, name string
	since         time.Time
	waits         bool
}

// activity keeps which commands run, from the events of the activities that
// run them. s.mu is held.
func (s *source) activity(run, kind, id, key, at string) {
	if s.view.Command == nil || id == "" {
		return
	}
	switch kind {
	case "activity.scheduled":
		name := s.view.Command(key)
		if name == "" {
			return
		}
		since, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			since = time.Now()
		}
		s.commands = append(s.commands, command{run: run, id: id, name: name, since: since})
	case "activity.completed", "activity.failed", "activity.cancelled", "activity.reconciliation_required":
		s.commands = slices.DeleteFunc(s.commands, func(c command) bool { return c.id == id })
	}
}

// at work words what runs now: the models and the commands. s.mu is held.
func (s *source) atWork(turns []string) string {
	var parts []string
	if len(turns) > 0 {
		parts = append(parts, "a model is working: "+strings.Join(turns, ", "))
	}
	var commands []string
	for _, c := range s.commands {
		if c.waits {
			continue // the line of the slots says so
		}
		line := tool.Line(c.name, tool.MaxName)
		// In steps, so that the line does not change at every look.
		if d := time.Since(c.since).Truncate(30 * time.Second); d > 0 {
			line += " (" + d.String() + ")"
		}
		commands = append(commands, line)
	}
	if len(commands) > 0 {
		parts = append(parts, "running: "+strings.Join(commands, ", "))
	}
	return strings.Join(parts, "; ")
}

// stream is one connection that follows the run and holds the daemon.
type stream struct {
	s      *source
	c      *conn
	after  uint64
	subs   map[uint64]string // run, by the id of its follow request
	dirty  bool              // an event came since the last read
	read   time.Time
	ended  time.Time // when the run was first seen ended
	broken error
}

// Follow implements etui.Source. The connection holds the daemon until the
// stream is closed.
func (s *source) Follow(ctx context.Context, after uint64) (etui.Stream, error) {
	c, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	st := &stream{s: s, c: c, after: after, subs: map[uint64]string{}}
	_, err = c.call(ctx, "daemon.hold", map[string]string{"reason": "lgs is following a run"}, nil)
	if err == nil {
		err = st.refresh(ctx)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return st, nil
}

// connect reaches the daemon, starting it when none answers, unless a person
// stopped it under a run that had not ended: a start would take the work up
// again, and pay for it.
func (s *source) connect(ctx context.Context) (*conn, error) {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if !stopped {
		return s.d.connect(ctx)
	}
	c, err := dial(ctx, s.d.socket(), s.d.client)
	if err != nil {
		return nil, s.wasStopped()
	}
	c.Close()
	s.mu.Lock()
	s.stopped = false
	s.mu.Unlock()
	return s.d.connect(ctx)
}

func (s *source) wasStopped() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asking() {
		return fmt.Errorf("the daemon of Centurion was stopped; %s", answerStarts)
	}
	return fmt.Errorf("the daemon of Centurion was stopped, so it is not started again. %s", strings.Join(s.afterStop(), ". "))
}

// afterStop says how to end the work or to go on with it, each short enough for
// a line of the screen.
func (s *source) afterStop() []string {
	end := s.view.Stop
	if end == "" {
		end = "lgs follow --stop " + s.run
	}
	return []string{"To end this: " + end, "To go on: " + ComeBack(s.run), "Going on pays again for a model turn that was cut off"}
}

// Close implements etui.Stream.
func (st *stream) Close() error { return st.c.Close() }

// Next implements etui.Stream.
func (st *stream) Next(ctx context.Context) (etui.Event, error) {
	for {
		if e, ok := st.s.at(st.after); ok {
			st.after = e.Seq
			return e, nil
		}
		if st.broken != nil {
			return etui.Event{}, st.broken
		}
		if st.done() {
			return etui.Event{}, io.EOF
		}
		next := st.read.Add(readEvery)
		if st.dirty {
			next = st.read.Add(readGap)
		}
		if !time.Now().Before(next) {
			if err := st.refresh(ctx); err != nil {
				return etui.Event{}, err
			}
			continue
		}
		m, err := st.c.read(ctx, next)
		switch {
		case errors.Is(err, errQuiet):
		case err != nil:
			return etui.Event{}, err
		default:
			st.take(m)
		}
	}
}

func (st *stream) done() bool {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	return st.s.over
}

// take handles a frame of a follow stream.
func (st *stream) take(m message) {
	id, ok := st.subs[m.ID]
	if !ok {
		return
	}
	switch m.Type {
	case "event":
		var e struct {
			Sequence uint64  `json:"sequence"`
			Command  *string `json:"command_key"`
			Type     string  `json:"type"`
			Activity string  `json:"activity_id"`
			At       string  `json:"at"`
		}
		if err := json.Unmarshal(m.Data, &e); err != nil {
			st.broken = err
			return
		}
		s := st.s
		s.mu.Lock()
		defer s.mu.Unlock()
		if e.Sequence <= s.cursor[id] {
			return
		}
		s.cursor[id] = e.Sequence
		st.dirty = true
		if e.Command != nil && !s.over {
			s.stepped(*e.Command)
			s.activity(id, e.Type, e.Activity, *e.Command, e.At)
		}
	case "end", "response":
		// The daemon is stopping or fell behind: follow again. It says that
		// it stops when a person or lgs stops it.
		st.broken = fmt.Errorf("the daemon stopped sending: %s", m.Reason)
		if m.Reason == "shutdown" && st.s.stop() {
			st.broken = st.s.wasStopped()
		}
	}
}

// refresh reads the run, follows the runs it has gained and makes the events
// of what changed.
func (st *stream) refresh(ctx context.Context) error {
	s := st.s
	st.dirty, st.read = false, time.Now()
	raw, err := st.c.call(ctx, "centurion.run.get", map[string]string{"run_id": s.run}, st.take)
	if err != nil {
		return err
	}
	var now state
	if err := json.Unmarshal(raw, &now); err != nil {
		return fmt.Errorf("unrecognized answer of centurion.run.get: %w", err)
	}
	following := map[string]bool{}
	for _, id := range st.subs {
		following[id] = true
	}
	for _, r := range now.Runs {
		if following[r.ID] || len(st.subs) >= maxFollows {
			continue
		}
		s.mu.Lock()
		after := s.cursor[r.ID]
		s.mu.Unlock()
		id, err := st.c.request("run.follow", map[string]any{"run_id": r.ID, "after_sequence": after, "until_settled": false})
		if err != nil {
			return err
		}
		st.subs[id] = r.ID
	}

	var turns []string
	for _, t := range now.Turns {
		name, over, err := st.working(ctx, t)
		if err != nil {
			return err
		}
		model := t.Vendor + " " + t.Model
		switch {
		case over:
		case name == "":
			turns = append(turns, model)
		default:
			turns = append(turns, name+" ("+model+")")
		}
	}

	of := map[string]bool{s.run: true}
	for _, r := range now.Runs {
		of[r.ID] = true
	}
	var waits string
	var queued map[string]bool // the runs that have a step waiting for a slot
	if !now.Ended {
		if waits, queued, err = st.waiting(ctx, of); err != nil {
			return err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return nil
	}
	if now.Ended {
		// The last events come first.
		if st.ended.IsZero() {
			st.ended = time.Now()
		}
		if s.cursor[s.run] < now.Last && time.Since(st.ended) < drainWait {
			st.dirty = true
			return nil
		}
	}
	if now.Step != nil {
		s.stepped(now.Step.Key)
	}
	// Nothing is at work once the run has ended.
	if now.Ended {
		turns, s.commands = nil, nil
	}
	for i := range s.commands {
		c := &s.commands[i]
		if c.waits && !queued[c.run] {
			c.since = time.Now() // it has its slot now
		}
		c.waits = queued[c.run]
	}
	if line := s.atWork(turns); line != s.turns {
		s.turns = line
		switch {
		case line != "":
			s.emit(etui.Event{Progress: line})
		case !now.Ended:
			s.emit(etui.Event{Progress: "no model or command is running"})
		}
	}
	// Said after the models at work, so that the line that stays is the one
	// that explains why nothing else happens.
	if waits != s.waits {
		s.waits = waits
		if waits != "" {
			s.emit(etui.Event{Progress: waits})
		} else if !now.Ended {
			s.emit(etui.Event{Progress: "no step waits for a slot any more"})
		}
	}
	open := map[string]bool{}
	for _, g := range now.Gates {
		open[g.ID] = true
	}
	for _, e := range s.events {
		if p := e.Prompt; p != nil && s.prompt[p.ID] && (now.Ended || !open[p.ID]) {
			s.prompt[p.ID] = false
			s.emit(etui.Event{Settled: &etui.Settlement{PromptID: p.ID}})
		}
	}
	next := etui.Working
	switch {
	case now.Ended && now.Status == "completed":
		next = etui.Finished
	case now.Ended && now.Status == "cancelled":
		next = etui.Cancelled
	case now.Ended:
		next = etui.Failed
	case len(now.Gates) > 0:
		next = etui.Waiting
	}
	event := etui.Event{}
	if next != s.state {
		s.state, event.State = next, next
	}
	if now.Ended {
		event.Result, event.Error = s.outcome(now)
		s.over = true
	}
	if event != (etui.Event{}) {
		s.emit(event)
	}
	if now.Ended {
		return nil
	}
	for _, g := range now.Gates {
		if _, seen := s.prompt[g.ID]; seen {
			continue
		}
		s.prompt[g.ID] = true
		// A kind this program does not know asks for authority.
		kind := etui.Approval
		if g.Kind == "question" {
			kind = etui.Question
		}
		s.emit(etui.Event{Prompt: &etui.Prompt{ID: g.ID, Kind: kind, Text: g.Prompt, Choices: g.Choices}})
	}
	return nil
}

// waiting says which pool of slots steps of the runs in of wait for, and who
// holds it, or "" when none waits or the daemon has no pools, and which runs wait.
func (st *stream) waiting(ctx context.Context, of map[string]bool) (string, map[string]bool, error) {
	if !slices.Contains(st.c.ops, "pool.list") {
		return "", nil, nil
	}
	raw, err := st.c.call(ctx, "pool.list", map[string]string{}, st.take)
	var refused *apiError
	switch {
	case errors.As(err, &refused):
		return "", nil, nil
	case err != nil:
		return "", nil, err
	}
	type slot struct {
		Run    string `json:"run_id"`
		Label  string `json:"label"`
		ForOne bool   `json:"waits_for_slot"`
	}
	var list struct {
		Pools []struct {
			Name    string `json:"name"`
			Holders []slot `json:"holders"`
			Waiters []slot `json:"waiters"`
		} `json:"pools"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return "", nil, nil
	}
	var said []string
	queued := map[string]bool{}
	for _, p := range list.Pools {
		waited := false
		for _, w := range p.Waiters {
			if w.ForOne && of[w.Run] {
				waited, queued[w.Run] = true, true
			}
		}
		if !waited {
			continue
		}
		var by []string
		for _, h := range p.Holders {
			switch {
			case h.Label != "":
				by = append(by, "the command "+tool.Quoted(h.Label))
			case of[h.Run]:
				by = append(by, "another step of this run")
			default:
				by = append(by, "a step of run "+tool.Line(h.Run, tool.MaxName))
			}
		}
		line := "waiting for a slot of the pool " + tool.Line(p.Name, tool.MaxName)
		if len(by) > 0 {
			slices.Sort(by)
			line += ", held by " + strings.Join(slices.Compact(by), " and ")
		}
		said = append(said, line)
	}
	return strings.Join(said, "; "), queued, nil
}

// working names what a turn works on, "" when that cannot be told, and says
// when the turn has ended since it was listed. A turn's run is asked once: its
// latest step names the work until the turn ends, though the run may go on to
// other work after it.
func (st *stream) working(ctx context.Context, t turn) (name string, over bool, err error) {
	s := st.s
	if s.view.Working == nil || t.Run == "" {
		return "", false, nil
	}
	id := turnID{t.Run, t.Started}
	s.mu.Lock()
	name, asked := s.names[id]
	s.mu.Unlock()
	if asked {
		return name, false, nil
	}
	raw, err := st.c.call(ctx, "centurion.run.get", map[string]string{"run_id": t.Run}, st.take)
	var refused *apiError
	var of state
	switch {
	case errors.As(err, &refused):
	case err != nil:
		return "", false, err
	case json.Unmarshal(raw, &of) != nil:
	case !slices.ContainsFunc(of.Turns, func(o turn) bool { return o.Run == id.run && o.Started == id.started }):
		return "", true, nil
	case of.Step != nil:
		name = s.view.Working(of.Step.Key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names[id] = name
	return name, false, nil
}

func (s *source) outcome(now state) (result, failure string) {
	switch s.state {
	case etui.Finished:
		var r struct {
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(now.Result, &r) != nil || r.Result == nil {
			return "", ""
		}
		if s.view.Result != nil {
			return s.view.Result(r.Result), ""
		}
		return words(r.Result, "summary"), ""
	case etui.Failed:
		if s.view.Failure != nil {
			return "", s.view.Failure(now.Error)
		}
		if text := words(now.Error, "message"); text != "" {
			return "", text
		}
		if string(now.Error) == "null" {
			return "", "no reason was recorded"
		}
		return "", string(now.Error)
	}
	return "", ""
}

// words is v when it is a string, else its member field when that is one.
func words(v json.RawMessage, field string) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var o map[string]any
	if json.Unmarshal(v, &o) == nil {
		s, _ = o[field].(string)
	}
	return s
}

// Answer implements etui.Source. An answer whose reply is lost is sent again
// under the same request key.
func (s *source) Answer(ctx context.Context, a etui.Answer) error {
	args := map[string]string{"target": a.PromptID}
	switch a.Decision {
	case etui.Approve, etui.Reject:
		args["decision"] = a.Decision.String()
		if a.Reason != "" {
			args["reason"] = a.Reason
		}
	default:
		args["answer"] = a.Text
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{s.nonce, a.PromptID, args["decision"], args["answer"], a.Reason}, "\x00")))
	args["request_key"] = hex.EncodeToString(sum[:20])
	for {
		c, err := s.d.connect(ctx)
		if err == nil {
			_, err = c.call(ctx, "centurion.gate.answer", args, nil)
			c.Close()
		}
		var refused *apiError
		var fatal *Error
		switch {
		case err == nil:
			return nil
		case errors.As(err, &fatal):
			return err
		case errors.As(err, &refused) && refused.Code != "unavailable":
			if r := refused.Details.Reason; r == "already_answered" || r == "run_ended" {
				return fmt.Errorf("%w: %s", etui.ErrSettled, refused.Message)
			}
			return fmt.Errorf("refused: %s", refused.Message)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the answer was not delivered: %w", err)
		case <-time.After(retry):
		}
	}
}
