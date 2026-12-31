package build

// The rehearsal: the workflows of a build, as this install lists them, run by
// centurion in a home and database of their own, with stand-ins in place of
// the build's steps and of the model host. Nothing of the person's is read or
// written by it, and it calls no model.
//
// A worker process does it, in a session of its own, and removes what it made
// when it ends. It ends too when the process that started it does.
//
// The worker is a step, which any caller can name. It takes no folder and no
// program from its input: it makes its own folder, and its programs and
// workflows are those of the install it is in.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/tool"
)

// Worker is the step that does a rehearsal.
const Worker = "build-rehearse-worker"

// rehearsalLasts is how long a rehearsal may take.
var rehearsalLasts = 10 * time.Minute

// The workflows of a build.
const (
	Workflow     = "legatus/build"
	UnitWorkflow = "legatus/build-unit"
	// draftWorkflow drafts the change that follows from answers.
	draftWorkflow = "legatus/build-draft"
)

// Rehearsed is what build-rehearse answers.
type Rehearsed struct {
	OK   bool   `json:"ok"`
	Why  string `json:"why,omitempty"`
	Said string `json:"said,omitempty"` // what the question says of it
}

// job is what the worker is told. No field names a path: whatever a caller
// writes on the worker's input is not run and not removed.
type job struct {
	Plan   Planned `json:"plan"`
	MaxUSD float64 `json:"max_usd"`
}

// rehearsalPrefix starts the names of the folders of a rehearsal.
const rehearsalPrefix = "lgs-rehearsal-"

// rehearse runs the build of the plan against stand-ins.
func (t Tools) rehearse(ctx context.Context, in stepInput) Rehearsed {
	fail := func(err error) Rehearsed { return Rehearsed{Why: tool.Line(err.Error(), 2*maxText)} }
	var j job
	if err := json.Unmarshal([]byte(in.Plan), &j.Plan); err != nil {
		return fail(err)
	}
	// The rehearsal is of the way through the run: the person's limit leaves
	// out neither units nor the review.
	j.MaxUSD = MostUSD
	if j.Plan.Review != nil {
		// Nor is what a recorded review would spare: the rehearsal has none.
		j.Plan.Review.Typical, j.Plan.Review.Again, j.Plan.Review.Fix = 0, false, false
	}
	// What an earlier run left to check is of the real units.
	j.Plan.Pending = nil
	// The worker makes its folder inside this one, so that a worker that was
	// killed leaves nothing: what is removed here is what was made here.
	dir, err := os.MkdirTemp("", rehearsalPrefix)
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(dir)
	data, err := json.Marshal(j)
	if err != nil {
		return fail(err)
	}
	cmd := exec.Command(t.Self, "step", Worker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(), "TMPDIR="+dir)
	var out, errw bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errw
	// The pipe stays open until the worker ends: its end tells the worker that
	// this process is gone.
	alive, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return fail(fmt.Errorf("the rehearsal did not start: %w", err))
	}
	_, werr := alive.Write(append(data, '\n'))
	err = cmd.Wait()
	var tried Rehearsed
	if json.Unmarshal(out.Bytes(), &tried) != nil {
		// It was killed. What it had started may still be writing.
		removeForGood(dir)
		return fail(fmt.Errorf("the rehearsal ended without an answer: %v %s", errors.Join(err, werr), errw.String()))
	}
	return tried
}

// removeForGood removes a folder until it has stayed away for two seconds, or
// half a minute has passed.
func removeForGood(dir string) {
	gone := time.Now()
	for end := gone.Add(30 * time.Second); time.Since(gone) < 2*time.Second && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Lstat(dir); err == nil {
			_ = os.RemoveAll(dir)
			gone = time.Now()
		}
	}
}

// RehearsalWorker does the rehearsal that the first line of in describes, and
// ends it when in does. t holds the programs of the install.
func (t Tools) RehearsalWorker(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReader(in)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var j job
	if err := json.Unmarshal(line, &j); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, rehearsalLasts)
	defer cancel()
	var left atomic.Bool // what started the worker is gone
	go func() {
		_, _ = io.Copy(io.Discard, r)
		left.Store(true)
		cancel()
	}()
	units, waves := 0, len(j.Plan.Stages)
	for _, stage := range j.Plan.Stages {
		for _, batch := range stage {
			units += len(batch)
		}
	}
	tried := Rehearsed{OK: true, Said: fmt.Sprintf("Rehearsal: passed. The build ran against stand-ins for %d units in %d stages and their review. "+
		"It shows that the build starts, reaches every stage and ends on this plan; not that a model will succeed, and no command of an eval ran.", units, waves)}
	if units == 0 {
		tried.Said = "Rehearsal: passed. The run ran against stand-ins and reached its end; no command of an eval ran."
	}
	dir, err := os.MkdirTemp("", rehearsalPrefix)
	if err != nil {
		return err
	}
	err = t.run(ctx, j, dir, units)
	if err != nil {
		tried = Rehearsed{Why: tool.Line(err.Error(), 2*maxText)}
	}
	// What started the worker is not there to remove its folder, which is
	// removed only when it is empty.
	if outer := os.TempDir(); left.Load() && strings.HasPrefix(filepath.Base(outer), rehearsalPrefix) {
		_ = os.Remove(outer)
	}
	return json.NewEncoder(out).Encode(tried)
}

// rehearsal is the folder of one rehearsal and what is run in it.
type rehearsal struct {
	ctx context.Context
	dir string
	env []string
}

func (d rehearsal) path(parts ...string) string {
	return filepath.Join(append([]string{d.dir}, parts...)...)
}

// command runs a program in the rehearsal's own environment.
func (d rehearsal) command(program string, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(d.ctx, program, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = d.dir, d.env, time.Second
	var errw bytes.Buffer
	cmd.Stderr = &errw
	out, err := cmd.Output()
	said := strings.TrimSpace(errw.String())
	if i := strings.LastIndex(said, "error:"); i > 0 {
		said = said[i:]
	}
	return out, said, err
}

// centurion runs a command of centurion on the rehearsal's database.
func (d rehearsal) centurion(centurion string, args ...string) ([]byte, string, error) {
	return d.command(centurion, append([]string{"--daemon", "never", "--database", d.path("c", "db"), "--json"}, args...)...)
}

func script(path, self string, args ...string) error {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	line := "#!/bin/sh\nexec " + quote(self)
	for _, a := range args {
		line += " " + quote(a)
	}
	return os.WriteFile(path, []byte(line+" \"$@\"\n"), 0o700)
}

// run runs the build's workflows with the stand-ins, and reports the part
// that failed.
func (t Tools) run(ctx context.Context, j job, made string, units int) error {
	defer os.RemoveAll(made)
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		return err
	}
	d := rehearsal{ctx: ctx, dir: dir}
	for _, sub := range []string{"home", "c", "w"} {
		if err := os.Mkdir(d.path(sub), 0o700); err != nil {
			return err
		}
	}
	// Nothing of this process's environment: no home, setting or key of the
	// person's reaches what runs here.
	d.env = []string{"HOME=" + d.path("home"), "PATH=/usr/bin:/bin", "TMPDIR=" + dir,
		"CENTURION_HOME=" + d.path("c"), "CENTURION_DATABASE=" + d.path("c", "db"),
		"CENTURION_CLAUDE=" + d.path("claude"), "CENTURION_CODEX=/usr/bin/false"}
	step := func(part string, said string, err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: it did not end in time", part)
		}
		return fmt.Errorf("%s: %v %s", part, err, said)
	}

	const writing = "writing the stand-ins"
	if err := t.standIn(j, d); err != nil {
		return fmt.Errorf("%s: %w", writing, err)
	}
	const loading = "loading the build in Centurion"
	// The list is the rehearsal's own: its workflows, and what the build of
	// this copy of them may be granted, its stand-in and its folder, and
	// nothing of the person's.
	config, err := folders.Set("", folders.WorkflowFolder, folders.Label("legatus"), d.path("workflows"))
	if err != nil {
		return fmt.Errorf("%s: %w", loading, err)
	}
	out, said, err := d.centurion(t.Centurion, "workflow", "digest", d.path("workflows"))
	if err != nil {
		return step(loading, said, err)
	}
	digests, err := folders.Digests(out)
	build, ok := digests[Workflow]
	if err != nil || !ok {
		return fmt.Errorf("%s: centurion does not say the digest of %s", loading, Workflow)
	}
	for _, g := range folders.Allow("rehearsal", build, d.path("w"), d.path("lgs")) {
		if config, err = folders.SetGrant(config, g); err != nil {
			return fmt.Errorf("%s: %w", loading, err)
		}
	}
	if err := os.WriteFile(d.path("c", "config.toml"), []byte(config), 0o600); err != nil {
		return err
	}
	if _, said, err := d.centurion(t.Centurion, "workflow", "install", Workflow, UnitWorkflow, ReviewWorkflow, draftWorkflow); err != nil {
		return step(loading, said, err)
	}

	input, err := json.Marshal(map[string]any{"project": "rehearsal", "node": "", "max_cost_usd": j.MaxUSD, "drafts": true,
		"lgs": d.path("lgs"), "work": d.path("w"), "programs": []string{d.path("lgs")}, "path": "",
		"env": map[string]string{"LEGATUS_HOME": dir}})
	if err != nil {
		return err
	}
	type runState struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Result struct {
			Result struct {
				State  string `json:"state"`
				Review struct {
					Reviewed bool   `json:"reviewed"`
					Why      string `json:"why"`
				} `json:"review"`
				Built  []struct{ Unit string }      `json:"built"`
				Failed []struct{ Unit, Why string } `json:"failed"`
			} `json:"result"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	start := func() (runState, string, error) {
		out, said, err := d.centurion(t.Centurion, "delivery", "start", Workflow, "--input", string(input), "--key", "rehearsal", "--local", "--wait")
		var r runState
		if json.Unmarshal(out, &r) != nil || r.Status == "" {
			return r, said, errors.Join(err, errors.New("no run"))
		}
		return r, said, nil
	}
	r, said, err := start()
	if err != nil {
		return step("starting the build", said, err)
	}
	// The gate of the change that an answer needs, and the build's own. They are
	// of this database alone.
	for gates := 0; r.Status == "waiting_user" && gates < 2; gates++ {
		if _, said, err := d.centurion(t.Centurion, "gate", "approve", r.ID, "--local"); err != nil {
			return step("passing the build's approval", said, err)
		}
		if r, said, err = start(); err != nil {
			return step("running the build", said, err)
		}
	}
	res := r.Result.Result
	switch {
	case r.Error != nil:
		return fmt.Errorf("running the build: %s", r.Error.Message)
	case r.Status != "completed":
		return fmt.Errorf("running the build: it did not end (%s)", r.Status)
	case len(res.Failed) > 0:
		return fmt.Errorf("the unit %s: %s", tool.Quoted(res.Failed[0].Unit), res.Failed[0].Why)
	case res.State == "stopped_at_cost":
		return fmt.Errorf("the limit of %.2f USD is too small for these units: --max-cost sets it, up to %.0f", j.MaxUSD, MostUSD)
	// The stand-in for the review leaves something to the person.
	case res.State != "waiting" || len(res.Built) != units:
		return fmt.Errorf("running the build: it reached %d of %d units (%s)", len(res.Built), units, res.State)
	case !res.Review.Reviewed:
		return fmt.Errorf("running the review: %s", res.Review.Why)
	}
	return nil
}

// standIn writes the stand-ins, and a copy of the build's workflows.
func (t Tools) standIn(j job, d rehearsal) error {
	answers, err := json.Marshal(j.Plan)
	if err != nil {
		return err
	}
	if err := os.WriteFile(d.path("plan.json"), answers, 0o600); err != nil {
		return err
	}
	// The program is named lgs, as the workflows name it.
	if err := script(d.path("lgs"), t.Self, "stand-in", "lgs", d.path("plan.json")); err != nil {
		return err
	}
	if err := script(d.path("claude"), t.Self, "stand-in", "claude"); err != nil {
		return err
	}
	for _, name := range []string{"workflows.json", "build/bundle.json", "build/main.lua", "build-unit/bundle.json", "build-unit/main.lua",
		"review/bundle.json", "review/main.lua", "build-draft/bundle.json", "build-draft/main.lua"} {
		data, err := os.ReadFile(filepath.Join(folders.Path(t.Home, "legatus"), name))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(d.path("workflows", name)), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(d.path("workflows", name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
