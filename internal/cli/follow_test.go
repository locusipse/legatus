//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/fakeforma"
	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/testenv"
)

// commandEnv makes the test binary run as lgs.
const commandEnv = "LGS_TEST_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(fakehost.Env) != "" {
		os.Exit(fakehost.Main())
	}
	if os.Getenv(fakeforma.Env) != "" {
		os.Exit(fakeforma.Main())
	}
	if os.Getenv(askEnv) != "" {
		askLater()
		os.Exit(0)
	}
	if os.Getenv(commandEnv) != "" {
		os.Exit(Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, "test"))
	}
	testenv.Clear()
	os.Exit(m.Run())
}

// running is a run of a stand-in daemon, and the lgs commands that see it.
func running(t *testing.T) (*fakedaemon.Daemon, func(args ...string) *exec.Cmd) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "lgf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, d := range []string{"bin", "c/data"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Never run: the stand-in already listens.
	if err := os.WriteFile(filepath.Join(root, "bin", "centuriond"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := fakedaemon.New(t, filepath.Join(root, "c/data/centurion.db.sock"))
	d.Add("r1", "")
	return d, func(args ...string) *exec.Cmd {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(self, args...)
		cmd.Env = []string{commandEnv + "=1", "HOME=" + root, "LEGATUS_HOME=" + root + "/l", "CENTURION_HOME=" + root + "/c",
			"PATH=" + root + "/bin:/usr/bin:/bin", "TERM=xterm-256color", "NO_COLOR=1"}
		return cmd
	}
}

func TestFollowOnATerminal(t *testing.T) {
	d, lgs := running(t)
	d.Open("r1", fakedaemon.Gate{ID: "g1", Kind: "question", Prompt: "Which colour?", Choices: []string{"red", "blue"}})

	// Leaving says how to come back and stops nothing.
	term := faketerm.Start(t, lgs("follow", "r1"))
	term.Wait("colour?")
	term.Send("q")
	if code := term.Exit(); code != ExitOK || !strings.Contains(term.Text(), "lgs follow r1") {
		t.Fatal(code, term.Text())
	}
	if len(d.Answers()) != 0 || len(d.Runs()) != 1 {
		t.Fatal(d.Answers(), d.Runs())
	}

	d.OnAnswer = func(run string, a fakedaemon.Answer) {
		if a.Gate == "g1" {
			d.Open(run, fakedaemon.Gate{ID: "g2", Kind: "approval", Prompt: "Paint it blue."})
			return
		}
		d.End(run, "completed", `"It is blue."`)
	}
	term = faketerm.Start(t, lgs("follow", "r1"))
	term.Wait("colour?")
	term.Send("2")
	term.Send("\r")
	term.Wait("Paint")
	term.Send("a")
	term.Send("\r")
	term.Send("y")
	if code := term.Exit(); code != ExitOK || !strings.Contains(term.Text(), "It is blue.") {
		t.Fatal(code, term.Text())
	}
	a := d.Answers()
	if len(a) != 2 || a[0].Answer != "blue" || a[1].Decision != "approve" {
		t.Fatalf("%+v", a)
	}
	if strings.Contains(strings.ToLower(term.Text()), "workflow") {
		t.Error(term.Text())
	}
}

func TestFollowWithoutATerminal(t *testing.T) {
	d, lgs := running(t)
	d.Open("r1", fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "Go on?"})
	d.OnAnswer = func(string, fakedaemon.Answer) {}

	// It says how to answer, answers nothing, and an interrupt leaves it.
	var out syncBuffer
	cmd := lgs("follow", "r1")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out.wait(t, "lgs centurion gate reject g1")
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	for _, want := range []string{"run r1\n", "lgs centurion gate approve g1", "to come back: lgs follow r1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	if len(d.AnswerKeys()) != 0 {
		t.Error("it answered")
	}

	// A failed run exits 1 with its reason; stopping and an unknown ID.
	d.End("r1", "failed", `{"code":"rejected","message":"Nothing was changed."}`)
	got, err := lgs("follow", "r1").CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(got), "Nothing was changed.") {
		t.Fatal(err, string(got))
	}
	d.Add("r2", "")
	if got, err = lgs("follow", "--stop", "r2").CombinedOutput(); err != nil || d.Calls("run.cancel") != 1 {
		t.Fatal(err, string(got))
	}
	got, err = lgs("follow", "nothing").CombinedOutput()
	if exit(err) != ExitFailed || !strings.Contains(string(got), "no work with the ID nothing") {
		t.Fatal(err, string(got))
	}
}

// syncBuffer is read while a command still writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) wait(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(s.String(), text) {
			return
		}
	}
	t.Fatalf("never wrote %q:\n%s", text, s.String())
}

func exit(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return 0
}
