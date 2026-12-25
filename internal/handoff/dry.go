package handoff

// The dry run: forma's own build, as `forma workflows` writes it, run by
// centurion in a home and database of its own, with lgts in place of the
// forma program and of the model host. Nothing of the person's is read or
// written by it, and it calls no model.
//
// A worker process does it, in a session of its own, and removes what it made
// when it ends. It ends too when the process that started it does.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/standin"
	"github.com/locusipse/legatus/internal/tool"
)

// Worker is the step that does a dry run.
const Worker = "handoff-dry-worker"

// dryLasts is how long a dry run of one build may take.
var dryLasts = 10 * time.Minute

// The names of forma's build in the folder of workflows it writes.
const buildName = "forma/build"

// job is what the worker is told.
type job struct {
	Forma     string          `json:"forma"`
	Centurion string          `json:"centurion"`
	Self      string          `json:"self"`
	Project   string          `json:"project"`
	Node      string          `json:"node"`
	MaxUSD    float64         `json:"max_usd"`
	Units     int             `json:"units"`
	Waves     int             `json:"waves"`
	Answers   standin.Answers `json:"answers"`
	// Dir is the folder of the dry run. The worker removes it, and so does the
	// process that made it, for a worker that was killed.
	Dir string `json:"dir"`
}

// dry runs one build of the plan against stand-ins.
func (t Tools) dry(p Plan, b Build) Tried {
	j := job{Forma: t.Forma, Centurion: t.Centurion, Self: t.Self, Project: p.Project.ID, Node: b.Node, MaxUSD: b.MaxUSD,
		Units: len(b.Units), Waves: len(b.waves), Answers: standin.Answers{Graph: p.Graph, Units: map[string]json.RawMessage{}}}
	fail := func(err error) Tried { return Tried{Why: tool.Line(err.Error(), maxText)} }
	// This plan: the answer forma gave, with the units this build is to build.
	answer := map[string]any{}
	for k, v := range b.plan.raw {
		answer[k] = v
	}
	// What the units require and this build does not build is built by then:
	// by an earlier build of the plan, or before it.
	var built []string
	var waves [][]json.RawMessage
	for _, wave := range b.waves {
		var units []json.RawMessage
		for _, u := range wave {
			units = append(units, u.raw)
			j.Answers.Units[u.Name] = u.raw
			for _, w := range u.Waits {
				if !slices.Contains(b.Units, w) && !slices.Contains(built, w) {
					built = append(built, w)
				}
			}
		}
		waves = append(waves, units)
	}
	answer["waves"] = waves
	answer["built"] = append(append([]string{}, b.plan.Built...), built...)
	var err error
	if j.Answers.Plan, err = json.Marshal(answer); err != nil {
		return fail(err)
	}
	if j.Dir, err = os.MkdirTemp("", "lgts-dry-"); err != nil {
		return fail(err)
	}
	defer os.RemoveAll(j.Dir)
	data, err := json.Marshal(j)
	if err != nil {
		return fail(err)
	}
	cmd := exec.Command(t.Self, "step", Worker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out, errw bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errw
	// The pipe stays open until the worker ends: its end tells the worker that
	// this process is gone.
	alive, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return fail(fmt.Errorf("the dry run did not start: %w", err))
	}
	_, werr := alive.Write(append(data, '\n'))
	err = cmd.Wait()
	var tried Tried
	if json.Unmarshal(out.Bytes(), &tried) != nil {
		// It was killed. What it had started may still be writing.
		removeForGood(j.Dir)
		return fail(fmt.Errorf("the dry run ended without an answer: %v %s", errors.Join(err, werr), errw.String()))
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

// DryWorker does the dry run that the first line of in describes, and ends it
// when in does.
func DryWorker(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReader(in)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var j job
	if err := json.Unmarshal(line, &j); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, dryLasts)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, r)
		cancel()
	}()
	tried := Tried{OK: true, Waves: j.Waves}
	if err := j.run(ctx); err != nil {
		tried = Tried{Why: tool.Line(err.Error(), 2*maxText)}
	}
	return json.NewEncoder(out).Encode(tried)
}

// dryRun is the folder of one dry run and what is run in it.
type dryRun struct {
	ctx context.Context
	dir string
	env []string
}

func (d dryRun) path(parts ...string) string {
	return filepath.Join(append([]string{d.dir}, parts...)...)
}

// command runs a program in the dry run's own environment.
func (d dryRun) command(program string, args ...string) ([]byte, string, error) {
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

// centurion runs a command of centurion on the dry run's database.
func (d dryRun) centurion(centurion string, args ...string) ([]byte, string, error) {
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

// run runs forma's build of the job with the stand-ins, and reports the part
// that failed.
func (j job) run(ctx context.Context) error {
	defer os.RemoveAll(j.Dir)
	dir, err := filepath.EvalSymlinks(j.Dir)
	if err != nil {
		return err
	}
	d := dryRun{ctx: ctx, dir: dir}
	for _, sub := range []string{"home", "c", "f"} {
		if err := os.Mkdir(d.path(sub), 0o700); err != nil {
			return err
		}
	}
	// Nothing of this process's environment: no home, setting or key of the
	// person's reaches what runs here.
	d.env = []string{"HOME=" + d.path("home"), "PATH=/usr/bin:/bin", "TMPDIR=" + dir,
		"FORMA_HOME=" + d.path("f"), "CENTURION_HOME=" + d.path("c"), "CENTURION_DATABASE=" + d.path("c", "db"),
		"CENTURION_CLAUDE=" + d.path("claude"), "CENTURION_CODEX=/usr/bin/false"}
	step := func(part string, said string, err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: it did not end in time", part)
		}
		return fmt.Errorf("%s: %v %s", part, err, said)
	}

	const writing = "writing forma's build"
	out, said, err := d.command(j.Forma, "workflows", "--json")
	var folder struct {
		Path      string `json:"path"`
		Workflows []struct {
			Name string `json:"name"`
		} `json:"workflows"`
	}
	if err != nil || json.Unmarshal(out, &folder) != nil || !strings.HasPrefix(folder.Path, d.path("f")+string(filepath.Separator)) {
		return step(writing, said, err)
	}
	var names []string
	for _, w := range folder.Workflows {
		if w.Name == buildName || strings.HasPrefix(w.Name, buildName+"-") {
			names = append(names, w.Name)
		}
	}
	if len(names) == 0 {
		return errors.New(writing + ": forma ships no build")
	}
	if err := j.standIn(d, folder.Path); err != nil {
		return fmt.Errorf("%s: %w", writing, err)
	}

	const loading = "loading it in Centurion"
	config := fmt.Sprintf("[workflow_folder.\"forma\"]\npath = %q\n", folder.Path)
	if err := os.WriteFile(d.path("c", "config.toml"), []byte(config), 0o600); err != nil {
		return err
	}
	if _, said, err := d.centurion(j.Centurion, append([]string{"workflow", "install"}, names...)...); err != nil {
		return step(loading, said, err)
	}

	input, err := json.Marshal(map[string]any{"project": j.Project, "node": j.Node, "max_cost_usd": j.MaxUSD})
	if err != nil {
		return err
	}
	type runState struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Result struct {
			State  string                       `json:"state"`
			Built  []struct{ Unit string }      `json:"built"`
			Failed []struct{ Unit, Why string } `json:"failed"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	start := func() (runState, string, error) {
		out, said, err := d.centurion(j.Centurion, "delivery", "start", buildName, "--input", string(input), "--key", "dry", "--local", "--wait")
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
	if r.Status == "waiting_user" {
		// The build's own gate, of this database alone.
		if _, said, err := d.centurion(j.Centurion, "gate", "approve", r.ID, "--local"); err != nil {
			return step("passing the build's approval", said, err)
		}
		if r, said, err = start(); err != nil {
			return step("running the build", said, err)
		}
	}
	res := r.Result
	switch {
	case r.Error != nil:
		return fmt.Errorf("running the build: %s", r.Error.Message)
	case r.Status != "completed":
		return fmt.Errorf("running the build: it did not end (%s)", r.Status)
	case len(res.Failed) > 0:
		return fmt.Errorf("the unit %s: %s", tool.Quoted(res.Failed[0].Unit), res.Failed[0].Why)
	case res.State == "stopped_at_cost":
		return fmt.Errorf("the limit of %.2f USD is too small for the units of a wave", j.MaxUSD)
	case res.State != "done" || len(res.Built) != j.Units:
		return fmt.Errorf("running the build: it reached %d of %d units (%s)", len(res.Built), j.Units, res.State)
	}
	return nil
}

// standIn writes the stand-ins, and puts the one of forma in the place of the
// forma program in the files of the build.
func (j job) standIn(d dryRun, folder string) error {
	answers, err := json.Marshal(j.Answers)
	if err != nil {
		return err
	}
	if err := os.WriteFile(d.path("answers.json"), answers, 0o600); err != nil {
		return err
	}
	if err := script(d.path("forma"), j.Self, "stand-in", "forma", d.path("answers.json")); err != nil {
		return err
	}
	if err := script(d.path("claude"), j.Self, "stand-in", "claude"); err != nil {
		return err
	}
	// The program the build may run is named by its bundles.
	program := ""
	bundles, err := filepath.Glob(filepath.Join(folder, "*", "bundle.json"))
	if err != nil {
		return err
	}
	for _, file := range bundles {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		var b struct {
			Name   string `json:"name"`
			Grants []struct {
				Capability string `json:"capability"`
				Limits     struct {
					Programs []string `json:"programs"`
				} `json:"limits"`
			} `json:"grants"`
		}
		if err := json.Unmarshal(data, &b); err != nil {
			return err
		}
		if b.Name != "build" {
			continue
		}
		for _, g := range b.Grants {
			if g.Capability == "process.exec" && len(g.Limits.Programs) == 1 {
				program = g.Limits.Programs[0]
			}
		}
	}
	plain := func(s string) bool { return s != "" && !strings.ContainsAny(s, "\"\\\n") }
	if !plain(program) || !plain(d.path("forma")) {
		return errors.New("the program of forma's build is not named as lgts knows it")
	}
	return filepath.WalkDir(folder, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		changed := bytes.ReplaceAll(data, []byte(`"`+program+`"`), []byte(`"`+d.path("forma")+`"`))
		if bytes.Equal(changed, data) {
			return nil
		}
		return os.WriteFile(path, changed, 0o600)
	})
}
