//go:build darwin || linux

package handoff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The sizes of a partial, sparse clone are read without fetching what it
// lacks: nothing is written in it, and its remote is not needed.
func TestSizesOfAPartialCloneAreReadWithoutFetching(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(args, string(out))
		}
		return string(out)
	}
	remote, clone := filepath.Join(root, "remote"), filepath.Join(root, "clone")
	for name, text := range map[string]string{"here.txt": "here", "far/away.txt": "not on this machine"} {
		file := filepath.Join(remote, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", remote)
	git("-C", remote, "config", "uploadpack.allowFilter", "true")
	git("-C", remote, "add", "--all")
	git("-C", remote, "commit", "-q", "-m", "files")
	git("clone", "-q", "--filter=blob:none", "--sparse", "file://"+remote, clone)
	held := git("-C", clone, "count-objects", "-v")

	check := func() {
		t.Helper()
		size, err := files(context.Background(), clone, "HEAD", "")
		// Both names, and the one file that is here.
		if err != nil || size != [2]int{len("here.txt") + len("far/away.txt") + 6, len("here")} {
			t.Fatal(size, err)
		}
		if now := git("-C", clone, "count-objects", "-v"); now != held || strings.TrimSpace(now) == "" {
			t.Fatal("objects were fetched:", held, now)
		}
	}
	check()
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	check()
}
