package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/tool"
)

// BranchPrefix starts the name of every branch a build writes.
const BranchPrefix = profile.BuildBranch

// A Repo is a code repository on this machine, by the folder of its main
// working tree. What git does here runs no hook and signs nothing.
type Repo struct{ Dir string }

// A ConflictError is work that does not merge with what the branch holds.
type ConflictError struct{ Files []string }

func (e *ConflictError) Error() string {
	return "it does not merge with what the branch holds: " + strings.Join(e.Files, ", ")
}

// command runs git on the repository in dir, with env added. The person's git
// settings reach it as this process's global configuration: see
// tool.UseGitSettings.
//
// Git reads the entry of every working tree and fails on one that another git is
// just making or removing, so what lgs does with them it does one at a time, on
// one lock of the repository, and again when the person's own git was in the way.
func (r Repo) command(dir string, env []string, args ...string) (string, int, error) {
	if args[0] != "worktree" {
		return r.run(dir, env, args...)
	}
	unlock, err := r.lockWorktrees(dir)
	if err != nil {
		return "", 0, err
	}
	defer unlock()
	for try := 1; ; try++ {
		out, code, err := r.run(dir, env, args...)
		if err == nil || try == 5 || !strings.Contains(err.Error(), "worktrees/") {
			return out, code, err
		}
		time.Sleep(time.Duration(try) * 100 * time.Millisecond)
	}
}

// lockWorktrees locks the folder that the working trees of a repository share.
// Nothing else is locked while it is held, and no hook or filter runs.
func (r Repo) lockWorktrees(dir string) (func(), error) {
	common, _, err := r.run(dir, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	f, err := os.Open(common)
	if err != nil {
		return nil, err
	}
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			if err != nil {
				f.Close()
				return nil, err
			}
			return func() { f.Close() }, nil
		}
	}
}

func (r Repo) run(dir string, env []string, args ...string) (string, int, error) {
	cmd := exec.Command("git", append([]string{"-C", dir,
		"-c", "user.useConfigOnly=true",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "commit.gpgsign=false",
		"-c", "maintenance.auto=false",
		"-c", "gc.auto=0",
	}, args...)...)
	cmd.Env = append(append(tool.GitEnv(), "LC_ALL=C"), env...)
	// A group of its own: a stop sent to the step does not cut a write in half.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	err := cmd.Run()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		if msg := strings.TrimSpace(said.String()); msg != "" {
			err = errors.New(msg)
		}
		err = fmt.Errorf("git %s in %s: %w", args[0], dir, err)
	}
	return strings.TrimRight(out.String(), "\r\n"), code, err
}

func (r Repo) git(args ...string) (string, error) {
	out, _, err := r.command(r.Dir, nil, args...)
	return out, err
}

// Head is the commit that is checked out in the person's working tree.
func (r Repo) Head() (string, error) { return r.git("rev-parse", "--verify", "HEAD^{commit}") }

// Changed is how many files of the person's working tree are not committed.
func (r Repo) Changed() (int, error) {
	// Looking writes nothing: status would else write the index again.
	out, _, err := r.command(r.Dir, []string{"GIT_OPTIONAL_LOCKS=0"}, "status", "--porcelain", "--untracked-files=normal")
	if err != nil || out == "" {
		return 0, err
	}
	return len(strings.Split(out, "\n")), nil
}

// Tip is the commit of a branch, or "" when there is none.
func (r Repo) Tip(branch string) (string, error) {
	out, code, err := r.command(r.Dir, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	if code == 1 {
		return "", nil
	}
	return out, err
}

// Contains reports whether the commit of is in the history of in.
func (r Repo) Contains(in, of string) (bool, error) {
	_, code, err := r.command(r.Dir, nil, "merge-base", "--is-ancestor", of, in)
	if code == 1 {
		return false, nil
	}
	return err == nil, err
}

// The trailers of a build's commit. `forma units` reads them: the format is a
// contract (docs/contracts.md).
const (
	unitTrailer = "Forma-Unit: "
	keyTrailer  = "Forma-Key: "
	evalTrailer = "Forma-Eval: "
	treeTrailer = "Forma-Tree: "
	readTrailer = "Forma-Judged: " // a quoted name of a file the judge was given
	// A quoted title of a finding the commit answers. forma reads past it.
	findingTrailer = "Forma-Finding: "
)

// Tree is the tree of a commit.
func (r Repo) Tree(commit string) (string, error) {
	return r.git("rev-parse", "--verify", commit+"^{tree}")
}

// Diff is the files that differ between two commits or trees, each with git's
// letter for how: A, M, D or T.
func (r Repo) Diff(from, to string) (map[string]string, error) {
	list, err := r.diff(from, to)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range list {
		out[c.path] = c.status
	}
	return out, nil
}

type change struct{ path, mode, status string }

func (r Repo) diff(from, to string) ([]change, error) {
	out, err := r.git("diff-tree", "-r", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	// ":<mode> <mode> <object> <object> <letter>", NUL, the name, NUL.
	parts := strings.Split(out, "\x00")
	var list []change
	for i := 0; i+1 < len(parts); i += 2 {
		if fields := strings.Fields(parts[i]); len(fields) == 5 {
			list = append(list, change{path: parts[i+1], mode: fields[1], status: fields[4]})
		}
	}
	return list, nil
}

// A Worktree is one working tree of a repository.
type Worktree struct {
	Path   string
	Head   string // the commit that is checked out
	Branch string // "" when detached
	Main   bool
}

// Worktrees lists the working trees, the person's first.
func (r Repo) Worktrees() ([]Worktree, error) {
	out, err := r.git("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			list = append(list, Worktree{Path: p, Main: len(list) == 0})
		} else if h, ok := strings.CutPrefix(l, "HEAD "); ok && len(list) > 0 {
			list[len(list)-1].Head = h
		} else if b, ok := strings.CutPrefix(l, "branch refs/heads/"); ok && len(list) > 0 {
			list[len(list)-1].Branch = b
		}
	}
	return list, nil
}

// Linked is the working tree at dir that is not the person's and holds no
// branch.
func (r Repo) Linked(dir string) (Worktree, error) {
	list, err := r.Worktrees()
	if err != nil {
		return Worktree{}, err
	}
	// A link is no working tree of a build's.
	want, err := os.Lstat(dir)
	if err != nil {
		return Worktree{}, err
	}
	for _, w := range list {
		if have, err := os.Lstat(w.Path); err == nil && os.SameFile(want, have) {
			if w.Main || w.Branch != "" {
				break
			}
			return w, nil
		}
	}
	return Worktree{}, fmt.Errorf("%s is no detached worktree of %s", dir, r.Dir)
}

// Branch makes the build branch at base when there is none, and returns its
// tip. A branch that is checked out, or that does not continue base, is
// refused.
func (r Repo) Branch(name, base string) (string, error) {
	list, err := r.Worktrees()
	if err != nil {
		return "", err
	}
	for _, w := range list {
		if w.Branch == name {
			return "", fmt.Errorf("%s is checked out in %s: check out another branch there", name, w.Path)
		}
	}
	tip, err := r.Tip(name)
	if err != nil {
		return "", err
	}
	if tip == "" {
		// The empty old value: only when there is no such branch.
		if _, err := r.git("update-ref", "refs/heads/"+name, base, ""); err != nil {
			return "", err
		}
		return base, nil
	}
	if ok, err := r.Contains(tip, base); err != nil {
		return "", err
	} else if !ok {
		return "", fmt.Errorf("%s is there already and does not continue %s", name, base)
	}
	return tip, nil
}

// AddWorktree checks a commit out, detached, in a new folder.
func (r Repo) AddWorktree(dir, commit string) error {
	r.RemoveWorktree(dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	// The files are written after the entry is made, off the lock: a filter of
	// the person's may take long.
	if _, err := r.git("worktree", "add", "--quiet", "--force", "--detach", "--no-checkout", dir, commit); err != nil {
		return err
	}
	_, _, err := r.command(dir, nil, "reset", "--quiet", "--hard", "--no-recurse-submodules")
	if err != nil {
		r.RemoveWorktree(dir)
	}
	return err
}

// RemoveWorktree removes a working tree a build made, with what is in it. One
// that is not there is no error.
func (r Repo) RemoveWorktree(dir string) error {
	// Of a link only the link goes: git would remove what it points at.
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(dir)
	}
	// The files first, off the lock: there may be much build output. Git's own
	// file goes last, by git with the entry, so that a removal that fails or is
	// cut off leaves no entry without a folder in the person's list.
	entries, readErr := os.ReadDir(dir)
	if readErr == nil {
		_ = os.Chmod(dir, 0o700)
		for _, e := range entries {
			if e.Name() != ".git" {
				_ = removeAll(filepath.Join(dir, e.Name()))
			}
		}
	}
	// Twice forced: one that was cut off while it was added is locked.
	_, gitErr := r.git("worktree", "remove", "--force", "--force", dir)
	err := removeAll(dir)
	// Git refuses a folder whose own file is gone, and drops the entry of one
	// that is gone whole.
	if gitErr != nil && readErr == nil && err == nil {
		_, _ = r.git("worktree", "remove", "--force", "--force", dir)
	}
	return err
}

// removeAll removes a folder and what is in it. A command may leave folders that
// let nothing be removed from them, as a module cache does: those in dir are
// made writable, and nothing a link in it names.
func removeAll(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// Snapshot writes the files of a working tree as a tree object: base with what
// is changed, added and removed there. Ignored files are left out. The index is
// a file of its own, and the .git of the folder is not read. files are those
// that differ from base.
func (r Repo) Snapshot(dir, base string) (tree string, files []string, err error) {
	common, err := r.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", nil, err
	}
	temp, err := os.MkdirTemp("", "lgs-build-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(temp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(temp, "index")}
	in := func(args ...string) (string, error) {
		out, _, err := r.command(dir, env, append([]string{"--git-dir=" + common, "--work-tree=" + dir}, args...)...)
		return out, err
	}
	if _, err := in("read-tree", base); err != nil {
		return "", nil, err
	}
	if _, err := in("add", "-A"); err != nil {
		return "", nil, err
	}
	if tree, err = in("write-tree"); err != nil {
		return "", nil, err
	}
	list, err := r.diff(base, tree)
	if err != nil {
		return "", nil, err
	}
	files = []string{}
	for _, c := range list {
		if c.mode == "160000" {
			return "", nil, fmt.Errorf("%s is a repository inside the repository, which a build does not commit", c.path)
		}
		files = append(files, c.path)
	}
	return tree, files, nil
}

// Merge is the tree of the branch's tip with the change from base to tree.
func (r Repo) Merge(base, tip, tree string) (string, error) {
	if tip == base {
		return tree, nil
	}
	theirs, err := r.git("commit-tree", tree, "-p", base, "-m", "work")
	if err != nil {
		return "", err
	}
	out, code, err := r.command(r.Dir, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "--merge-base="+base, tip, theirs)
	// The tree, then the names of what conflicts, each ended by a NUL.
	parts := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	if code == 1 {
		return "", &ConflictError{Files: parts[1:]}
	}
	return parts[0], err
}

// CommitTree makes a commit that no branch names yet.
func (r Repo) CommitTree(tree, parent, message string) (string, error) {
	return r.git("commit-tree", tree, "-p", parent, "-m", message)
}

// Move sets a branch from one commit to another in one step.
func (r Repo) Move(branch, to, from string) error {
	_, err := r.git("update-ref", "refs/heads/"+branch, to, from)
	return err
}

// Message is the message of the commit that holds a unit that passed. An empty
// change is committed too: the commit is what says the unit is built. tree is
// the tree the commit is made of, read what the judge was given, and findings
// the titles of the findings of a review that a patch answers.
func Message(u *Unit, results []Result, tree string, read, findings []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Build: %s\n\n%s%s\n%s%s\n%s%s\n", u.Unit, unitTrailer, u.ID, keyTrailer, u.Key, treeTrailer, tree)
	for _, r := range results {
		fmt.Fprintf(&b, "%s%s %s\n", evalTrailer, r.ID, r.Status)
	}
	for _, name := range slices.Compact(slices.Sorted(slices.Values(read))) {
		fmt.Fprintf(&b, "%s%s\n", readTrailer, strconv.Quote(name))
	}
	for _, title := range findings {
		// Quoted, it is one line, whatever a model wrote.
		fmt.Fprintf(&b, "%s%s\n", findingTrailer, strconv.Quote(tool.Line(title, maxTitle)))
	}
	return b.String()
}

// answers reports whether a commit answers a finding of a review, and each of
// the titles that are given.
func answers(ctx context.Context, dir, commit string, titles ...string) (bool, error) {
	content, err := tool.GitRead(ctx, dir, nil, "--no-replace-objects", "cat-file", "commit", commit)
	if err != nil {
		return false, fmt.Errorf("read %s: git cat-file: %w", tool.Quoted(dir), err)
	}
	message := string(content) + "\n"
	for _, title := range titles {
		if !strings.Contains(message, "\n"+findingTrailer+strconv.Quote(tool.Line(title, maxTitle))+"\n") {
			return false, nil
		}
	}
	return strings.Contains(message, "\n"+findingTrailer), nil
}
