// Package run does a piece of work that Centurion runs: it checks what the
// work needs, starts it or joins the run already doing it, shows it on the
// run screen and sends the person's answers. It asks Centurion through its
// programs and its daemon's run contract, and opens none of its files but
// config.toml.
package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

// Exit codes of what can be known before anything is started.
const (
	ExitFailed    = 1   // the work failed or was stopped
	ExitOld       = 4   // a tool is too old
	ExitNotListed = 5   // Centurion does not list the work
	ExitNoDaemon  = 6   // Centurion's daemon does not start or answer
	ExitNoHost    = 7   // an agent host is missing
	ExitNoTool    = 127 // a tool is not installed
)

// Error is a failure with its exit code. Its message is for the person.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

func fail(code int, format string, a ...any) error { return &Error{code, fmt.Sprintf(format, a...)} }

// The budget of a run that may wait a day at a question: the profile
// `centurion delivery start` gives a run.
var budget = map[string]int64{
	"input_bytes": 16 << 20, "result_bytes": 16 << 20, "evidence_bytes": 16 << 20,
	"activity_concurrency": 4, "attempt_ceiling": 4096,
	"run_deadline_ms": (24 * time.Hour).Milliseconds(), "effect_log_bytes": 256 << 20,
}

// commandWait is how long one command of a tool may take.
var commandWait = time.Minute

// workDir is the folder of the Legatus home that records which run does
// which work.
const workDir = "work"

// Need is a tool the work uses: it is too old when running it with Args
// fails.
type Need struct {
	Tool string
	Args []string
	// Says is what the answer has to hold, whatever the status, or "":
	// Centurion answers --help of a command it does not know with its own help
	// and status 0.
	Says string
	// Help marks a help probe of Centurion: since an older one answers it with
	// status 0, a failure is of something else and is left to the work to say.
	Help bool
}

// Request is one piece of work.
type Request struct {
	// Workflow is the prefixed name, such as legatus/repair.
	Workflow string
	// Work identifies what is worked on. While a run does it, another start
	// joins that run.
	Work  string
	Input any
	Needs []Need
	// Hosts are the agent host programs the work calls: claude or codex.
	Hosts []string
	// Limit says what the work may cost at most. It is printed before a new
	// run starts; a start that joins one prints that run's.
	Limit string
	// Covers are the things a run of this work changes, when another work of
	// the same workflow may change one of them too.
	Covers []string
	// Budget is what the run is given more or less of than other work.
	Budget map[string]int64
	// Kept is said on joining, of what was asked that the run does not take up.
	Kept string
}

// Client starts and follows work.
type Client struct {
	Home    string // the Legatus home
	Self    string // the running program
	Version string
	In      io.Reader
	Out     io.Writer
	Say     func(format string, a ...any)
	// Views words each kind of work, by workflow name.
	Views map[string]View
}

func (c *Client) say(format string, a ...any) {
	if c.Say != nil {
		c.Say(format, a...)
	}
}

func (c *Client) find(name string) (string, error) {
	p, err := route.Find(c.Home, c.Self, name)
	if errors.Is(err, route.ErrNotFound) {
		return "", fail(ExitNoTool, "%v", err)
	}
	return p, err
}

// centurionHome is the home the centurion programs use: CENTURION_HOME, else
// the one the install's launchers set, else Centurion's own.
func (c *Client) centurionHome() (string, error) {
	if h := os.Getenv("CENTURION_HOME"); h != "" {
		return h, nil
	}
	if _, err := manifest.Read(c.Home); err == nil {
		return filepath.Join(c.Home, "centurion"), nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".centurion"), nil
}

// daemon finds Centurion's programs and database, as the run contract says.
func (c *Client) daemon() (*daemon, error) {
	program, err := c.find("centuriond")
	if err != nil {
		return nil, err
	}
	db := os.Getenv("CENTURION_DATABASE")
	if db == "" {
		h, err := c.centurionHome()
		if err == nil {
			db, err = service.Database(h)
		}
		if err != nil {
			return nil, err
		}
	}
	if db, err = filepath.Abs(db); err != nil {
		return nil, err
	}
	return &daemon{database: db, program: program, client: "lgs/" + c.Version}, nil
}

func (c *Client) command(ctx context.Context, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	var errw bytes.Buffer
	cmd.Stderr = &errw
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(errw.String()))
	}
	if err == nil {
		tool.Tell(ctx, errw.String())
	}
	return out, err
}

// workflow is one entry of `centurion workflow list --json`.
type workflow struct {
	Name     string
	Entry    string
	Problems []string
}

// listed returns the work's workflow and the others of its folder that can
// run, which it may start.
func (c *Client) listed(ctx context.Context, centurion, name string) ([]string, error) {
	out, err := c.command(ctx, centurion, "workflow", "list", "--json")
	var l struct {
		Format    string
		Workflows []workflow
	}
	// Exit 2 is a command Centurion does not know.
	var exit *exec.ExitError
	switch {
	case err != nil && guarded(err) != nil:
		return nil, guarded(err)
	case errors.As(err, &exit) && exit.ExitCode() == 2:
		return nil, fail(ExitOld, "this Centurion cannot do this (%v); run 'lgs update'", err)
	case err != nil:
		home, herr := c.centurionHome()
		if herr != nil {
			return nil, herr
		}
		return nil, fail(ExitNotListed, "Centurion cannot list its workflows (%v); correct what it says, in %s if it names that file", err, filepath.Join(home, "config.toml"))
	}
	if json.Unmarshal(out, &l) != nil || l.Format != "centurion.workflows.v1" {
		return nil, fail(ExitOld, "this Centurion answers in a way lgs does not know; run 'lgs update'")
	}
	for _, w := range l.Workflows {
		if w.Name != name {
			continue
		}
		if len(w.Problems) > 0 {
			return nil, fail(ExitNotListed, "Centurion cannot do this: %s; run 'lgs check'", w.Problems[0])
		}
		names := []string{name}
		for _, o := range l.Workflows {
			if o.Entry == w.Entry && o.Name != name && o.Name != "" && len(o.Problems) == 0 {
				names = append(names, o.Name)
			}
		}
		return names, nil
	}
	return nil, fail(ExitNotListed, "Centurion does not list what lgs needs for this (%s); run 'lgs install', then 'lgs check'", name)
}

var hostNames = map[string]string{"claude": "Claude Code", "codex": "Codex"}

// host checks that Centurion can find an agent host, where it looks: the
// program CENTURION_<NAME> names, else PATH.
func host(name string) error {
	p := os.Getenv("CENTURION_" + strings.ToUpper(name))
	if p == "" {
		p = name
	}
	if _, err := exec.LookPath(p); err != nil {
		return fail(ExitNoHost, "%s (%s) was not found; install it, sign in and run this again", hostNames[name], p)
	}
	return nil
}

// record is what the Legatus home keeps of a piece of work.
type record struct {
	Workflow string `json:"workflow"`
	Work     string `json:"work"`
	Key      string `json:"request_key"`
	Input    string `json:"input_sha256"`
	Run      string `json:"run_id"`
	Limit    string `json:"limit,omitempty"`
	// Covers are the request's, to find runs that overlap.
	Covers []string `json:"covers,omitempty"`
	// Paid says that what the run cost has been counted, and Owed is what runs
	// before it cost that has not.
	Paid bool    `json:"paid,omitempty"`
	Owed float64 `json:"owed_usd,omitempty"`
}

// Unpaid is the run that last did the work of req, while what it cost has not
// been counted, or "", with what is owed from runs before it.
func (c *Client) Unpaid(req Request) (string, float64, error) {
	_, r, unlock, err := c.claim(req)
	if err != nil {
		return "", 0, err
	}
	unlock()
	if r.Run == "" || r.Paid {
		return "", 0, nil
	}
	return r.Run, r.Owed, nil
}

// Owe keeps with the run id what runs before it cost that is not counted.
func (c *Client) Owe(req Request, id string, usd float64) error {
	return c.mark(req, id, func(r *record) { r.Owed = usd })
}

// Paid keeps that what the run id cost has been counted.
func (c *Client) Paid(req Request, id string) error {
	return c.mark(req, id, func(r *record) { r.Paid = true })
}

// mark changes the record of the work of req while it is that of the run id.
func (c *Client) mark(req Request, id string, set func(*record)) error {
	path, r, unlock, err := c.claim(req)
	if err != nil {
		return err
	}
	defer unlock()
	if r.Run != id {
		return nil
	}
	set(&r)
	return save(path, r)
}

func newKey() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// claim locks the workflow's records and reads the work's, so that two starts
// at once make one run.
func (c *Client) claim(req Request) (path string, r record, unlock func(), err error) {
	dir := filepath.Join(c.Home, workDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", r, nil, err
	}
	sum := sha256.Sum256([]byte(req.Workflow + "\x00" + req.Work))
	path = filepath.Join(dir, hex.EncodeToString(sum[:16])+".json")
	all := sha256.Sum256([]byte(req.Workflow))
	f, err := os.OpenFile(filepath.Join(dir, hex.EncodeToString(all[:16])+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", r, nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return "", r, nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	data, err := os.ReadFile(path)
	if err == nil {
		// A damaged record is no record.
		if json.Unmarshal(data, &r) != nil {
			r = record{}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		f.Close()
		return "", r, nil, err
	}
	return path, r, func() { f.Close() }, nil
}

func save(path string, r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o600)
}

// NeedsGrants is the least Centurion lgs runs its workflows on: one whose list
// of what a run may be granted holds for one exact workflow, and carries a
// person's approvals over an update. An older one ignores or refuses the grants
// of an install, or has them hold for any workflow. It is known by the command
// that carries them.
var NeedsGrants = Need{Tool: "centurion", Args: []string{"grant", "carry", "--help"}, Says: "Usage: centurion grant carry ", Help: true}

// Check fails when a tool the work needs is missing or too old.
func (c *Client) Check(ctx context.Context, needs []Need) error {
	for _, n := range needs {
		program, err := c.find(n.Tool)
		if err != nil {
			return err
		}
		out, err := c.command(ctx, program, n.Args...)
		if err != nil && n.Help {
			// The failure is of something else, and the work says which.
			continue
		}
		answer := string(out)
		if err != nil {
			answer += err.Error()
		}
		// One that cannot read its settings answers nothing of what it is.
		if err != nil && n.Says != "" && !strings.Contains(answer, n.Says) && strings.Contains(answer, "config.toml") {
			return fmt.Errorf("%s cannot read its settings: %w", n.Tool, err)
		}
		if err != nil && n.Says == "" || !strings.Contains(answer, n.Says) {
			command := n.Tool + " " + strings.Join(n.Args[:len(n.Args)-1], " ")
			return fail(ExitOld, "%s is too old for this: it has no '%s'; run 'lgs update'", n.Tool, command)
		}
	}
	return nil
}

// FormaWorkflows fails when the workflows Forma writes are of the form that
// the Centurion of NeedsGrants does not take: an extraction would be refused
// after its turns were paid. Forma writes them into a folder of its own here,
// and nothing of the person's is touched.
func (c *Client) FormaWorkflows(ctx context.Context) error {
	forma, err := c.find("forma")
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "lgs-forma-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	written := func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, commandWait)
		defer cancel()
		cmd := exec.CommandContext(ctx, forma, "workflows")
		cmd.WaitDelay = time.Second
		cmd.Env = append(os.Environ(), "FORMA_HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return os.ReadFile(filepath.Join(home, "workflows", "extract", "bundle.json"))
	}
	data, err := written()
	var bundle struct {
		Schema int `json:"schema_version"`
	}
	if err == nil {
		err = json.Unmarshal(data, &bundle)
	}
	switch {
	case err != nil:
		return fail(ExitOld, "forma is too old for this, or cannot write its workflows (%v); run 'lgs update'", err)
	case bundle.Schema < 2:
		return fail(ExitOld, "forma is too old for this: its workflows are in a form this Centurion does not take; run 'lgs update'")
	}
	return nil
}

// Stale is the refusal when the daemon that serves is not of the installed
// Centurion, or nil. An update leaves a daemon running, which would take up the
// new workflows without what they rely on. It starts no daemon and stops none.
func (c *Client) Stale(ctx context.Context) error {
	d, err := c.daemon()
	if err != nil {
		return err
	}
	dc, err := dial(ctx, d.socket(), d.client)
	if err != nil {
		return nil
	}
	dc.Close()
	centurion, err := c.find("centurion")
	if err != nil {
		return err
	}
	out, err := c.command(ctx, centurion, "version")
	installed, _, _ := strings.Cut(string(out), "\n")
	if err != nil || installed == "" || dc.server == "" || dc.server == installed {
		return nil
	}
	return fail(ExitOld, "the Centurion daemon that is running is %s, and the installed one is %s; run 'lgs stop centurion', then run this again", dc.server, installed)
}

// underDaemon is what the engine says when it will not migrate a database that
// a running daemon serves.
const underDaemon = "a daemon is serving "

// guarded is that refusal with what to do about it, or nil for another error.
func guarded(err error) error {
	_, words, found := strings.Cut(err.Error(), underDaemon)
	if !found {
		return nil
	}
	return fail(ExitOld, "%s%s; run 'lgs stop centurion', then run this again", underDaemon, strings.TrimSpace(words))
}

// Start does the work of req and follows it. What can be known early is
// checked first, and nothing is changed when a check fails.
func (c *Client) Start(ctx context.Context, req Request) error {
	_, err := c.StartRun(ctx, req)
	return err
}

// StartRun is Start, and says which run did the work, also one that ended
// badly: "" when there was none.
func (c *Client) StartRun(ctx context.Context, req Request) (string, error) {
	if err := c.Check(ctx, req.Needs); err != nil {
		return "", err
	}
	for _, h := range req.Hosts {
		if err := host(h); err != nil {
			return "", err
		}
	}
	centurion, err := c.find("centurion")
	if err != nil {
		return "", err
	}
	d, err := c.daemon()
	if err != nil {
		return "", err
	}
	// Under a daemon of another version nothing is asked of the database: a run
	// that is open is joined, and none is started.
	if stale := c.Stale(ctx); stale != nil {
		if joined, err := c.Join(ctx, req); joined || err != nil {
			_, _, r, _ := c.active(ctx, req)
			return r.Run, err
		}
		return "", stale
	}
	names, err := c.listed(ctx, centurion, req.Workflow)
	if err != nil {
		return "", err
	}
	dc, err := d.connect(ctx)
	if err != nil {
		return "", err
	}
	defer dc.Close()
	id, err := c.begin(ctx, d, dc, centurion, names, req)
	if err != nil {
		return "", err
	}
	return id, c.follow(ctx, d, id, c.Views[req.Workflow])
}

// running reports whether there is a run id that has not ended.
func running(ctx context.Context, dc *conn, id string) (bool, error) {
	now, err := get(ctx, dc, id)
	var refused *apiError
	if errors.As(err, &refused) && refused.Code == "not_found" {
		return false, nil
	}
	return err == nil && !now.Ended, err
}

// Active is the run that is doing the work of req, or "".
func (c *Client) Active(ctx context.Context, req Request) (string, error) {
	_, _, r, err := c.active(ctx, req)
	return r.Run, err
}

// Recorded reports whether this home holds a record of work of workflow.
func (c *Client) Recorded(workflow string) bool {
	return slices.ContainsFunc(c.records(), func(r record) bool { return r.Workflow == workflow && r.Run != "" })
}

// Open is a run of workflow that this home recorded and that has not ended,
// among those of picks by their work and what it covers: the request to join it
// and its ID, or "".
func (c *Client) Open(ctx context.Context, workflow string, of func(work string, covers []string) bool) (Request, string, error) {
	for _, r := range c.records() {
		if r.Workflow != workflow || r.Run == "" || !of(r.Work, r.Covers) {
			continue
		}
		req := Request{Workflow: workflow, Work: r.Work, Covers: r.Covers}
		if id, err := c.Active(ctx, req); err != nil || id != "" {
			return req, id, err
		}
	}
	return Request{}, "", nil
}

// active is Active with the daemon that has the run and its record.
func (c *Client) active(ctx context.Context, req Request) (*daemon, bool, record, error) {
	_, r, unlock, err := c.claim(req)
	if err != nil {
		return nil, false, record{}, err
	}
	unlock()
	if r.Run == "" {
		return nil, false, record{}, nil
	}
	d, err := c.daemon()
	if err != nil {
		return nil, false, record{}, err
	}
	dc, err := d.connect(ctx)
	if err != nil {
		return nil, false, record{}, err
	}
	on, err := running(ctx, dc, r.Run)
	dc.Close()
	if err != nil || !on {
		return nil, false, record{}, err
	}
	return d, true, r, nil
}

// Result is what the run id finished with, or nil while it has not ended and
// when it ended with no result.
func (c *Client) Result(ctx context.Context, id string) (json.RawMessage, error) {
	d, err := c.daemon()
	if err != nil {
		return nil, err
	}
	dc, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer dc.Close()
	now, err := get(ctx, dc, id)
	if err != nil || !now.Ended || len(now.Result) == 0 {
		return nil, err
	}
	var of struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(now.Result, &of); err != nil {
		return nil, err
	}
	return of.Result, nil
}

// Join follows the run that is doing the work of req, and reports whether
// there was one. It starts none.
func (c *Client) Join(ctx context.Context, req Request) (bool, error) {
	d, on, r, err := c.active(ctx, req)
	if !on {
		return false, err
	}
	c.joining(r, req)
	return true, c.follow(ctx, d, r.Run, c.Views[req.Workflow])
}

// input is what a run of req is given. Legatus's own workflows are also told
// which program is lgs and which folder they run it in: their manifests grant
// those two by these fields, or lgs in a list of programs. Both are written as they resolve, which is what
// Centurion compares with what the person has allowed.
func (c *Client) input(req Request) (json.RawMessage, error) {
	data, err := json.Marshal(req.Input)
	if err != nil || !strings.HasPrefix(req.Workflow, "legatus/") {
		return data, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("the input of %s is not an object", req.Workflow)
	}
	program := c.Self
	if _, err := manifest.Read(c.Home); err == nil {
		program = filepath.Join(c.Home, "bin", "lgs")
	}
	work := filepath.Join(c.Home, workDir)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return nil, err
	}
	paths := map[string]string{"lgs": program, "work": work}
	for field, path := range paths {
		to, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("find %s: %w", path, err)
		}
		paths[field] = to
		if fields[field], err = json.Marshal(to); err != nil {
			return nil, err
		}
	}
	// A list of programs is granted as one, and lgs is one of them.
	if list, ok := fields["programs"]; ok {
		var others []string
		if err := json.Unmarshal(list, &others); err != nil {
			return nil, fmt.Errorf("the programs of %s are not a list", req.Workflow)
		}
		others = slices.DeleteFunc(others, func(p string) bool { return p == paths["lgs"] })
		if fields["programs"], err = json.Marshal(append([]string{paths["lgs"]}, others...)); err != nil {
			return nil, err
		}
	}
	return json.Marshal(fields)
}

// begin returns the run that does the work: the one already doing it, else a
// new one.
func (c *Client) begin(ctx context.Context, d *daemon, dc *conn, centurion string, names []string, req Request) (string, error) {
	input, err := c.input(req)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(input)
	digest := hex.EncodeToString(sum[:])
	path, r, unlock, err := c.claim(req)
	if err != nil {
		return "", err
	}
	defer unlock()
	if r.Run != "" {
		if on, err := running(ctx, dc, r.Run); err != nil {
			return "", err
		} else if on {
			c.joining(r, req)
			return r.Run, nil
		}
		r = record{}
	}
	if other, err := c.overlapping(ctx, dc, req); err != nil {
		return "", err
	} else if other.Run != "" {
		if slices.ContainsFunc(req.Covers, func(x string) bool { return !slices.Contains(other.Covers, x) }) {
			return "", fail(ExitFailed, "part of this is already under way, and nothing was started: follow it with '%s', and run this again when it has ended", ComeBack(other.Run))
		}
		c.joining(other, req)
		return other.Run, nil
	}
	for i, name := range names {
		if _, err := c.command(ctx, centurion, "workflow", "install", name); err != nil {
			if refusal := guarded(err); refusal != nil {
				return "", refusal
			}
			if i == 0 {
				return "", fail(ExitNotListed, "Centurion could not take up %s: %v", name, err)
			}
			c.say("warning: %v", err)
		}
	}
	// The key is written before the start, so that a start whose reply was
	// lost is found again rather than made twice.
	if r.Key == "" || r.Input != digest {
		r = record{Workflow: req.Workflow, Work: req.Work, Key: newKey(), Input: digest, Limit: req.Limit, Covers: req.Covers}
		if err := save(path, r); err != nil {
			return "", err
		}
	}
	if req.Limit != "" {
		c.say("%s", req.Limit)
	}
	given := maps.Clone(budget)
	maps.Copy(given, req.Budget)
	args := map[string]any{"bundle": req.Workflow, "input": json.RawMessage(input), "request_key": r.Key, "budget": given}
	raw, err := dc.call(ctx, "run.start_bundle", args, nil)
	var refused *apiError
	if err != nil && !errors.As(err, &refused) {
		again, cerr := d.connect(ctx)
		if cerr != nil {
			return "", cerr
		}
		defer again.Close()
		raw, err = again.call(ctx, "run.start_bundle", args, nil)
	}
	if err != nil {
		return "", fail(ExitFailed, "Centurion refused to start this: %v", err)
	}
	var reply struct {
		Run struct{ ID string }
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Run.ID == "" {
		return "", errors.New("unrecognized answer of run.start_bundle")
	}
	r.Run = reply.Run.ID
	return r.Run, save(path, r)
}

func (c *Client) joining(r record, req Request) {
	c.say("this is already under way; joining it")
	if r.Limit != "" {
		c.say("its limit is that of the start that made it, whatever is asked now: %s", r.Limit)
	}
	if req.Kept != "" {
		c.say("%s", req.Kept)
	}
}

// records reads what the Legatus home keeps of the runs.
func (c *Client) records() []record {
	files, _ := filepath.Glob(filepath.Join(c.Home, workDir, "*.json"))
	var out []record
	for _, f := range files {
		var r record
		if data, err := os.ReadFile(f); err == nil && json.Unmarshal(data, &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// overlapping is a run of another work of the same workflow that covers one of
// the request's things and has not ended, or no record.
func (c *Client) overlapping(ctx context.Context, dc *conn, req Request) (record, error) {
	for _, r := range c.records() {
		if r.Run == "" || r.Workflow != req.Workflow || r.Work == req.Work ||
			!slices.ContainsFunc(req.Covers, func(x string) bool { return slices.Contains(r.Covers, x) }) {
			continue
		}
		if on, err := running(ctx, dc, r.Run); err != nil {
			return record{}, err
		} else if on {
			return r, nil
		}
	}
	return record{}, nil
}

func get(ctx context.Context, c *conn, id string) (state, error) {
	var s state
	raw, err := c.call(ctx, "centurion.run.get", map[string]string{"run_id": id}, nil)
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	return s, err
}

// view is how the run's work is worded, by the record of who started it.
func (c *Client) view(id string) View {
	for _, r := range c.records() {
		if r.Run == id {
			return c.Views[r.Workflow]
		}
	}
	return View{}
}

// known connects and checks that there is a run id.
func (c *Client) known(ctx context.Context, id string) (*daemon, *conn, error) {
	d, err := c.daemon()
	if err != nil {
		return nil, nil, err
	}
	dc, err := d.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err := get(ctx, dc, id); err != nil {
		dc.Close()
		var refused *apiError
		if errors.As(err, &refused) && refused.Code == "not_found" {
			return nil, nil, fail(ExitFailed, "there is no work with the ID %s", id)
		}
		return nil, nil, err
	}
	return d, dc, nil
}

// Follow shows the run id, which some start made.
func (c *Client) Follow(ctx context.Context, id string) error {
	d, dc, err := c.known(ctx, id)
	if err != nil {
		return err
	}
	dc.Close()
	return c.follow(ctx, d, id, c.view(id))
}

// Cancel stops the run id.
func (c *Client) Cancel(ctx context.Context, id string) error {
	_, dc, err := c.known(ctx, id)
	if err != nil {
		return err
	}
	defer dc.Close()
	now, err := get(ctx, dc, id)
	if err != nil {
		return err
	}
	if now.Ended {
		c.say("it had already ended")
		return nil
	}
	if _, err := dc.call(ctx, "run.cancel", map[string]string{"run_id": id, "request_key": newKey()}, nil); err != nil {
		return fail(ExitFailed, "it was not stopped: %v", err)
	}
	c.say("stopped")
	return nil
}

// ComeBack is the command that shows a run again.
func ComeBack(id string) string { return "lgs follow " + id }

// answerHint says how to answer from the command line.
func answerHint(p etui.Prompt) string {
	gate := "lgs centurion gate "
	if p.Kind == etui.Question {
		if len(p.Choices) > 0 {
			return gate + "answer " + p.ID + " " + strings.Join(p.Choices, "|")
		}
		return gate + "answer " + p.ID + " 'your answer'"
	}
	return gate + "approve " + p.ID + "\n" + gate + "reject " + p.ID + " --reason 'why'"
}

// follow shows the run until it ends or the person leaves. Leaving does not
// stop it.
func (c *Client) follow(ctx context.Context, d *daemon, id string, view View) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	out, err := etui.Run(ctx, newSource(d, id, view), etui.Options{RunID: id, In: c.In, Out: c.Out, AnswerHint: answerHint})
	switch {
	case out.Left || ctx.Err() != nil && !out.State.Final():
		c.say("the work goes on; to come back: %s", ComeBack(id))
		return nil
	case err != nil:
		return fmt.Errorf("%w; to come back: %s", err, ComeBack(id))
	case out.State == etui.Failed:
		return fail(ExitFailed, "it failed")
	case out.State == etui.Cancelled:
		return fail(ExitFailed, "it was stopped")
	}
	return nil
}
