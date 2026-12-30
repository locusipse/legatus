//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/faketerm"
)

// Against a built Centurion, named by these: install a release whose
// Centurion is that build and whose Legatus folder holds the run package's
// test workflow, check it, then follow a run on a terminal and answer it.
// Every home is temporary; uninstall stops its daemon.
func TestInstallAndFollowWithARealCenturion(t *testing.T) {
	centurion, centuriond := os.Getenv("LGS_E2E_CENTURION"), os.Getenv("LGS_E2E_CENTURIOND")
	if centurion == "" || centuriond == "" {
		t.Skip("set LGS_E2E_CENTURION and LGS_E2E_CENTURIOND to a built Centurion")
	}
	// A socket path is short.
	root, err := os.MkdirTemp("/tmp", "lgi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("HOME", root)
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, v := range []string{"LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE"} {
		t.Setenv(v, "")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	comps := fake.WithWorkflows(fake.Standard("1"), "legatus")
	comps["centurion"]["bin/centurion"] = "#!/bin/sh\nexec '" + centurion + "' \"$@\"\n"
	comps["centurion"]["bin/centuriond"] = "#!/bin/sh\nexec '" + centuriond + "' \"$@\"\n"
	// The folder holds only this test's workflow: a real Centurion reads none of
	// the stand-in's.
	for name := range comps["legatus"] {
		if strings.HasPrefix(name, "share/legatus/workflows/") {
			delete(comps["legatus"], name)
		}
	}
	for _, name := range []string{"workflows.json", "paint/bundle.json", "paint/main.lua"} {
		data, err := os.ReadFile(filepath.Join("..", "run", "testdata", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		comps["legatus"]["share/legatus/workflows/"+name] = string(data)
	}
	release := fake.Write(t, t.TempDir(), "1", platform, comps, program)
	lgs(t, "install", "--from-dir", release, "--fresh")
	t.Cleanup(func() { t.Log(lgs(t, "uninstall")) })
	if out := lgs(t, "check"); !strings.Contains(out, "the install is sound") {
		t.Fatal(out)
	}

	command := func(args ...string) *exec.Cmd {
		cmd := exec.Command(self, args...)
		cmd.Env = append(os.Environ(), commandEnv+"=1", "TERM=xterm-256color", "NO_COLOR=1")
		return cmd
	}
	bin := filepath.Join(root, ".legatus", "bin", "centurion")
	for _, args := range [][]string{{"workflow", "install", "example/paint"}} {
		if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	// Start through the daemon the follow command starts.
	out, err := exec.Command(bin, "--json", "delivery", "start", "example/paint", "--input", `{"wall":"fence"}`).Output()
	if err != nil {
		t.Fatal(string(out), err)
	}
	var run struct {
		ID  string
		Run struct{ ID string }
	}
	if err := json.Unmarshal(out, &run); err != nil {
		t.Fatal(string(out), err)
	}
	id := run.ID + run.Run.ID

	term := faketerm.Start(t, command("follow", id))
	term.Wait("fence?")
	term.Send("1")
	term.Send("\r")
	term.Wait("fence red.")
	term.Send("q")
	if code := term.Exit(); code != ExitOK || !strings.Contains(term.Text(), "lgs follow "+id) {
		t.Fatal(code, term.Text())
	}
	term = faketerm.Start(t, command("follow", id))
	term.Wait("fence red.")
	term.Send("a")
	term.Send("\r")
	term.Send("y")
	if code := term.Exit(); code != ExitOK || !strings.Contains(term.Text(), "The fence is red.") {
		t.Fatal(code, term.Text())
	}
}
