package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// An update from a home of a real Centurion 0.4.0, with a run that waits, to a
// later Centurion: the later one reads nothing of the database until it has
// written to it, which the update sees to, running nothing. A release is named
// as its Centurion is, which Centurion records.
func TestAnUpdateOpensTheDatabaseOfAnEarlierCenturion(t *testing.T) {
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
	dir := fake.Write(t, t.TempDir(), "0.4.0", platform, release("0.4.0", old), program)
	run := func(env []string, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(env []string, name string, args ...string) string {
		t.Helper()
		out, err := run(env, name, args...)
		if err != nil {
			t.Fatal(name, args, err, out)
		}
		return out
	}
	must(nil, built, "install", "--from-dir", dir)
	home := filepath.Join(user, ".legatus")
	ours := []string{"CENTURION_HOME=" + filepath.Join(home, "centurion")}
	t.Cleanup(func() { _, _ = run(ours, next, "serve", "stop") })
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
	must(ours, old, "--daemon", "never", "bundle", "install", bundle)
	must(ours, old, "--daemon", "never", "run", "start", "wait", "--local", "--input", "{}")
	id := strings.Fields(must(ours, old, "--daemon", "never", "run", "list"))[0]
	if out, err := run(ours, next, "--daemon", "never", "run", "list"); err == nil || !strings.Contains(out, "older_database") {
		t.Fatal("the later Centurion read it:", err, out)
	}

	fake.Write(t, dir, "0.5.0", platform, release("0.5.0", next), program)
	said := must(nil, built, "update", "--go-on")
	if !strings.Contains(said, "release 0.5.0") || strings.Contains(said, "could not open") ||
		!strings.Contains(said, "runs that have not ended: "+id+" (pending)") {
		t.Fatal(said)
	}
	// Read without a daemon, as the screen does: the run is there as it was,
	// and nothing was started or run.
	if out := must(ours, next, "--daemon", "never", "run", "list"); !strings.Contains(out, id) || !strings.Contains(out, "pending  sequence 1 ") {
		t.Fatal("the run is not as it was:", out, said)
	}
	if out := must(ours, next, "serve", "status"); !strings.Contains(out, "no daemon serves") {
		t.Fatal(out)
	}
	t.Log(said)

	// Going back puts the backup in place: the old Centurion has its run again.
	fake.Write(t, dir, "0.4.0", platform, release("0.4.0", old), program)
	said = must(nil, built, "update", "--release", "0.4.0", "--go-on")
	if !strings.Contains(said, "is now as it was backed up in") {
		t.Fatal(said)
	}
	if out := must(ours, old, "--daemon", "never", "run", "list"); !strings.Contains(out, id) || !strings.Contains(out, "pending  sequence 1 ") {
		t.Fatal("the run is not as it was:", out, said)
	}
	t.Log(said)
}
