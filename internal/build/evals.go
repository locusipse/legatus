package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// An Outcome is what was found of one eval.
type Outcome struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"`
	Detail   string   `json:"detail,omitempty"`
	Measured string   `json:"measured,omitempty"`
	Evidence []string `json:"evidence,omitempty"` // of a verdict
}

// The most of a detail that is kept.
const (
	maxDetail = 4000
	// The detail of a command holds the end of each of its two streams.
	maxCommandDetail = 2 * maxDetail
)

// Settle gives each eval of a unit one status, from what its commands did and
// what the judge said. A command's eval is only its command's, a judged eval
// passes only with evidence, and an eval nobody spoke of fails. Where one eval
// is spoken of twice, what does not pass wins. passed is true when none fails.
func Settle(evals []Eval, commands, verdicts []Outcome) (results []Result, passed bool) {
	passed = true
	find := func(list []Outcome, id string) (Outcome, bool) {
		found, ok := Outcome{}, false
		for _, o := range list {
			if o.ID == id && (!ok || o.Status != StatusPass) {
				found, ok = o, true
			}
		}
		return found, ok
	}
	for _, e := range evals {
		r := Result{ID: e.ID, Status: StatusFail}
		switch e.Method {
		case NotRun:
			r.Status, r.Detail = StatusSkip, e.Why
		case ByCommand:
			if o, ok := find(commands, e.ID); ok {
				r.Status, r.Detail = o.Status, o.Detail
			} else {
				r.Detail = "its command was not run"
			}
		default:
			o, ok := find(verdicts, e.ID)
			switch {
			case !ok:
				r.Detail = "the judge gave no verdict"
			case o.Status != StatusPass:
				r.Detail = o.Detail
			case !slices.ContainsFunc(o.Evidence, func(s string) bool { return strings.TrimSpace(s) != "" }):
				r.Detail = "the verdict names no evidence"
			default:
				r.Status, r.Detail, r.Measured = o.Status, o.Detail, o.Measured
			}
		}
		if r.Status != StatusPass && r.Status != StatusSkip {
			r.Status, passed = StatusFail, false
		}
		most := maxDetail
		if e.Method == "command" {
			most = maxCommandDetail
		}
		if len(r.Detail) > most {
			r.Detail = strings.ToValidUTF8(r.Detail[:most], "")
		}
		results = append(results, r)
	}
	return results, passed
}

// A command is given no variable that names a tool's home or holds a key of a
// model's vendor. GIT_CONFIG_NOSYSTEM stays: a run sets it to keep the
// machine's git configuration, and its credential helper, from its commands.
var withheld = []string{"FORMA_", "LEGATUS_", "LGS_", "CENTURION_", "PLANAR_", "ANTHROPIC_", "CLAUDE_", "OPENAI_", "CODEX_", "GIT_"}

// passed are those of them a command keeps. They say which slots its step holds,
// so that a command that runs `centurion pool run` itself does not wait for its
// own step, and whose pool that is.
var passed = []string{"GIT_CONFIG_NOSYSTEM=", "CENTURION_POOL_LEASE=", "CENTURION_POOL_DATABASE="}

// RunCommands runs the commands of an eval in dir, one after another, and
// stops at the first that fails. Each runs as this process does, with no
// sandbox, and is ended with all it started after its limit, or when ctx ends.
func RunCommands(ctx context.Context, dir string, e Eval, limit func(argv []string) time.Duration) Outcome {
	var env []string
	for _, v := range os.Environ() {
		of := func(p string) bool { return strings.HasPrefix(v, p) }
		if slices.ContainsFunc(passed, of) || !slices.ContainsFunc(withheld, of) {
			env = append(env, v)
		}
	}
	out := Outcome{ID: e.ID, Status: StatusPass}
	var said []string
	for _, argv := range e.Commands {
		why, tail := runCommand(ctx, dir, env, argv, limit(argv))
		line := "`" + strings.Join(argv, " ") + "` succeeded"
		if why != "" {
			line = "`" + strings.Join(argv, " ") + "` " + why + "\n" + tail
			out.Status = StatusFail
		}
		said = append(said, strings.TrimSpace(line))
		if why != "" {
			break
		}
	}
	out.Detail = strings.Join(said, "\n")
	return out
}

func runCommand(ctx context.Context, dir string, env, argv []string, limit time.Duration) (why, output string) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	var said tail
	cmd.Stdout, cmd.Stderr = &said, &said
	// A group of its own, so that what it starts ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = kill
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		kill() // what it left behind
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		why = fmt.Sprintf("did not end in %s", limit)
	case ctx.Err() != nil:
		why = "was stopped"
	case errors.As(err, &exit):
		why = "failed: " + exit.String()
	case err != nil:
		why = "could not be run: " + err.Error()
	}
	return why, strings.ToValidUTF8(string(said.b), "?")
}

// tail keeps the last of what is written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > maxDetail/2 {
		t.b = bytes.Clone(t.b[len(t.b)-maxDetail/2:])
	}
	return len(p), nil
}
