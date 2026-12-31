package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/faketerm"
)

// realUpdate is a home for two releases of real Centurions, 0.4.0 and a later
// one, with a run that waits in it.
type realUpdate struct {
	old, next, user, home, dir, built, platform, id string
	program                                         []byte
	ours                                            []string
	release                                         func(rel, centurion string) fake.Components
}

func newRealUpdate(t *testing.T, installed []byte) *realUpdate {
	t.Helper()
	old, next := os.Getenv("LGS_E2E_CENTURION_040"), os.Getenv("LGS_E2E_CENTURION_CHECK")
	if old == "" || next == "" {
		t.Skip("set LGS_E2E_CENTURION_040 and LGS_E2E_CENTURION_CHECK to built Centurions")
	}
	// Short, for the daemon's socket.
	user, err := os.MkdirTemp("/tmp", "lgs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(user) })
	t.Setenv("HOME", user)
	t.Setenv("TERM", "dumb")
	for _, v := range []string{"LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE"} {
		t.Setenv(v, "")
	}
	built := filepath.Join(t.TempDir(), "lgs")
	if out, err := exec.Command("go", "build", "-o", built, "../../cmd/lgs").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	program, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	release := func(rel, centurion string) fake.Components {
		c := fake.Standard(rel)
		for _, name := range []string{"centurion", "centuriond"} {
			c["centurion"]["bin/"+name] = "#!/bin/sh\ncase \"${1:-}\" in --version) echo '" + name + " " + rel + "'; exit 0 ;; esac\n" +
				"exec '" + filepath.Join(filepath.Dir(centurion), name) + "' \"$@\"\n"
		}
		return c
	}
	if installed == nil {
		installed = program
	}
	dir := fake.Write(t, t.TempDir(), "0.4.0", platform, release("0.4.0", old), installed)
	w := &realUpdate{old: old, next: next, user: user, dir: dir, built: built, platform: platform, program: program, release: release}
	first := filepath.Join(t.TempDir(), "lgs")
	if err := os.WriteFile(first, installed, 0o700); err != nil {
		t.Fatal(err)
	}
	w.must(t, nil, first, "install", "--from-dir", dir)
	w.home = filepath.Join(user, ".legatus")
	w.ours = []string{"CENTURION_HOME=" + filepath.Join(w.home, "centurion")}
	t.Cleanup(func() { _, _ = w.run(w.ours, next, "serve", "stop") })
	bundle := filepath.Join(user, "wait")
	for name, text := range map[string]string{
		"bundle.json": `{"schema_version":1,"name":"wait","version":1,"entry":"main.lua","lua_version":"5.5","engine_version":"lua-5.5-v11",` +
			`"input_contract":{"schema_version":1,"additional_properties":true,"required":{}},"authorized_principals":["local"],"grants":[]}`,
		"main.lua": "return function() workflow.receive(\"go\") end\n",
	} {
		if err := os.MkdirAll(bundle, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.must(t, w.ours, old, "--daemon", "never", "bundle", "install", bundle)
	w.must(t, w.ours, old, "--daemon", "never", "run", "start", "wait", "--local", "--input", "{}")
	w.id = strings.Fields(w.must(t, w.ours, old, "--daemon", "never", "run", "list"))[0]
	return w
}

func (w *realUpdate) run(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (w *realUpdate) must(t *testing.T, env []string, name string, args ...string) string {
	t.Helper()
	out, err := w.run(env, name, args...)
	if err != nil {
		t.Fatal(name, args, err, out)
	}
	return out
}

// publish adds release rel, with the lgs of this source.
func (w *realUpdate) publish(t *testing.T, rel, centurion string, program []byte) {
	t.Helper()
	fake.Write(t, w.dir, rel, w.platform, w.release(rel, centurion), program)
}

// waits fails unless the run waits as it did, as centurion lists it.
func (w *realUpdate) waits(t *testing.T, centurion, said string) {
	t.Helper()
	if out := w.must(t, w.ours, centurion, "--daemon", "never", "run", "list"); !strings.Contains(out, w.id) || !strings.Contains(out, "pending  sequence 1 ") {
		t.Fatal("the run is not as it was:", out, said)
	}
}

// An update from a home of a real Centurion 0.4.0, with a run that waits, to a
// later Centurion: the later one reads nothing of the database until it has
// written to it, which the update sees to, running nothing. A release is named
// as its Centurion is, which Centurion records.
func TestAnUpdateOpensTheDatabaseOfAnEarlierCenturion(t *testing.T) {
	w := newRealUpdate(t, nil)
	if out, err := w.run(w.ours, w.next, "--daemon", "never", "run", "list"); err == nil || !strings.Contains(out, "older_database") {
		t.Fatal("the later Centurion read it:", err, out)
	}

	w.publish(t, "0.5.0", w.next, w.program)
	said := w.must(t, nil, w.built, "update", "--go-on")
	if !strings.Contains(said, "release 0.5.0") || strings.Contains(said, "could not open") ||
		!strings.Contains(said, "runs that have not ended: "+w.id+" (pending)") {
		t.Fatal(said)
	}
	// Read without a daemon, as the screen does: the run is there as it was,
	// and nothing was started or run.
	w.waits(t, w.next, said)
	if out := w.must(t, w.ours, w.next, "serve", "status"); !strings.Contains(out, "no daemon serves") {
		t.Fatal(out)
	}
	t.Log(said)

	// Going back puts the backup in place: the old Centurion has its run again.
	w.publish(t, "0.4.0", w.old, w.program)
	said = w.must(t, nil, w.built, "update", "--release", "0.4.0", "--go-on")
	if !strings.Contains(said, "is now as it was backed up in") {
		t.Fatal(said)
	}
	w.waits(t, w.old, said)
	t.Log(said)
}

// From the published lgs, which knows no flag for going on: the line that the
// update prints works as it is, a no and Ctrl-C leave that lgs in place, and
// going back hands over to it and puts the backup in place.
func TestAnUpdateFromThePublishedLgs(t *testing.T) {
	published := os.Getenv("LGS_E2E_PUBLISHED")
	if published == "" {
		t.Skip("set LGS_E2E_PUBLISHED to the lgs of release 2027.1.1")
	}
	old, err := os.ReadFile(published)
	if err != nil {
		t.Fatal(err)
	}
	w := newRealUpdate(t, old)
	t.Setenv("TERM", "xterm")
	w.publish(t, "0.5.0", w.next, w.program)
	lgs := filepath.Join(w.home, "bin", "lgs")
	installed := func() {
		t.Helper()
		if now, err := os.ReadFile(lgs); err != nil || !bytes.Equal(now, old) {
			t.Fatal("bin/lgs is not the published one", err)
		}
		if m := w.must(t, nil, lgs, "check"); !strings.Contains(m, "release 0.4.0 is installed") {
			t.Fatal(m)
		}
	}
	for _, answer := range []string{"n\r", "\x03"} {
		term := faketerm.Start(t, exec.Command(lgs, "update"))
		term.Wait("[y/N]")
		term.Send(answer)
		if code := term.Exit(); code != 1 {
			t.Fatal(code, term.Text())
		}
		installed()
	}
	said, err := w.run(nil, lgs, "update")
	_, line, ok := strings.Cut(said, "To install it all the same, run: ")
	if err == nil || !ok {
		t.Fatal(err, said)
	}
	installed()
	line, _, _ = strings.Cut(line, "\n")
	said = w.must(t, nil, "/bin/sh", "-c", line)
	t.Log(line, "\n", said)
	w.waits(t, w.next, said)

	w.publish(t, "0.4.0", w.old, old)
	said = w.must(t, []string{"LGS_GO_ON=1"}, lgs, "update", "--release", "0.4.0")
	if !strings.Contains(said, "is now as it was backed up in") {
		t.Fatal(said)
	}
	w.waits(t, w.old, said)
	installed()
}
