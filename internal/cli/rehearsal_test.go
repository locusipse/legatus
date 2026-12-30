package cli

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/locusipse/legatus/internal/manifest"
)

// The step that does a rehearsal is run by lgs alone, but any caller can name
// it: what it is told must choose no folder it removes and no program it runs.
func TestARehearsalWorkerTakesNoFolderAndNoProgramFromItsInput(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workflows, err := filepath.Abs("../../workflows")
	if err != nil {
		t.Fatal(err)
	}
	home, victim, tmp := filepath.Join(root, "home"), filepath.Join(root, "victim"), filepath.Join(root, "tmp")
	for _, dir := range []string{filepath.Join(home, "bin"), filepath.Join(home, "share", "legatus"), victim, tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// An install, with this test as its lgs and a centurion that notes that it
	// ran. The program the input names notes the same, elsewhere.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	lgs := filepath.Join(home, "bin", "lgs")
	noting := func(path, mark string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n: >'"+mark+"'\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ran, theirs := filepath.Join(root, "ran"), filepath.Join(root, "theirs")
	noting(filepath.Join(home, "bin", "centurion"), ran)
	noting(filepath.Join(victim, "program"), theirs)
	if err := os.WriteFile(lgs, data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(home, manifest.Manifest{Home: home}); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(home, "share", "legatus", "workflows"), os.DirFS(workflows)); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(lgs, "step", "build-rehearse-worker")
	// Nor does its environment choose another install.
	cmd.Env = []string{commandEnv + "=1", "HOME=" + root, "TMPDIR=" + tmp, "PATH=/usr/bin:/bin", "LEGATUS_HOME=" + victim}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	job, err := json.Marshal(map[string]any{"dir": victim, "centurion": filepath.Join(victim, "program"),
		"self": filepath.Join(victim, "program"), "workflows": workflows, "plan": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	// The input stays open, as it does while what started the worker lives.
	if _, err := in.Write(append(job, '\n')); err != nil {
		t.Fatal(err)
	}
	said, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, string(said))
	}
	if _, err := os.Stat(filepath.Join(victim, "program")); err != nil {
		t.Error("the folder the input names was removed:", err)
	}
	if _, err := os.Stat(theirs); err == nil {
		t.Error("the program the input names ran")
	}
	if _, err := os.Stat(ran); err != nil {
		t.Error("the install's centurion did not run:", string(said))
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Error("left:", left, err)
	}
}
