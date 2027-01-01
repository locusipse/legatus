package build

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func scratchRepo(t *testing.T) (Repo, string) {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	r := Repo{Dir: dir}
	commit, err := r.Head()
	if err != nil {
		t.Fatal(err)
	}
	return r, commit
}

// The units of a build make and remove copies of one repository at once. Git
// reads the entry of every working tree and fails on one that is half there.
func TestCopiesOfOneRepositoryAreMadeAtOnce(t *testing.T) {
	r, commit := scratchRepo(t)
	temp := t.TempDir()
	var group sync.WaitGroup
	var mu sync.Mutex
	failed := []string{}
	note := func(err error) {
		if err != nil {
			mu.Lock()
			defer mu.Unlock()
			failed = append(failed, err.Error())
		}
	}
	const workers, each = 8, 150
	for w := range workers {
		group.Go(func() {
			for i := range each {
				dir := filepath.Join(temp, fmt.Sprintf("%d-%d", w, i), "tree")
				note(r.AddWorktree(dir, commit))
				_, err := r.git("worktree", "list", "--porcelain")
				note(err)
				note(r.RemoveWorktree(dir))
			}
		})
	}
	group.Wait()
	if len(failed) > 0 {
		t.Errorf("%d of %d failed, the first: %s", len(failed), 3*workers*each, failed[0])
	}
	if out, _ := r.git("worktree", "list", "--porcelain"); strings.Count(out, "worktree ") != 1 {
		t.Error("left:", out)
	}
}

// A person's own git takes no lock of ours.
func TestACopyIsTriedAgainBesideAnotherGit(t *testing.T) {
	r, commit := scratchRepo(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, temp := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in *'worktree add'*) if [ $(wc -c < " + bin + "/n) -lt 2 ]; then printf x >> " + bin +
		"/n; echo 'fatal: failed to read .git/worktrees/tree1/commondir' >&2; exit 128; fi;; esac\nexec " + real + " \"$@\"\n"
	for name, text := range map[string]string{"git": script, "n": ""} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := filepath.Join(temp, "tree")
	if err := r.AddWorktree(dir, commit); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Linked(dir); err != nil {
		t.Error(err)
	}
}
