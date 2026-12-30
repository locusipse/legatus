package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The launcher asks forma what it can do before it runs it. Every forma command
// puts back a change that was cut short and says so: the question is asked of
// no home, so that the command the person ran is the one that says it.
func TestTheFormaLauncherAsksOfNoHome(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for name, content := range map[string][]byte{
		"current/forma/bin/forma": []byte("#!/bin/sh\necho \"$FORMA_HOME $1\" >>'" + log + "'\n"),
		"bin/forma":               launcher(dir, "forma", "forma"),
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(filepath.Join(dir, "bin", "forma"), "project")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	got, err := os.ReadFile(log)
	want := "/dev/null config\n" + filepath.Join(dir, "forma") + " project\n"
	if err != nil || string(got) != want {
		t.Fatalf("%q, want %q: %v", strings.TrimSpace(string(got)), want, err)
	}
}
