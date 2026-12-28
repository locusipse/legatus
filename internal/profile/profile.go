// Package profile is what `lgs build` knows of how a repository is built: the
// commands, which of them are heavy and how long each may take. It is a file of
// lgs in the project's folder, never in a code repository, and forma does not
// read it. A person approves what a model drafted of it, and may edit it.
//
// A profile is kept per repository and branch, with the git hash of each file
// it was drawn from: it is out of date when one of them has another hash at the
// commit to be built.
package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// The limits of what a profile says.
const (
	// MostSeconds is the most one command may be given. A step of a build that
	// runs commands lasts four hours at most, the making of its worktree
	// included: a command that is cut off at its own limit must fail its eval,
	// not end the step.
	MostSeconds = 4*60*60 - 5*60
	maxCommands = 40
	maxWords    = 30
	maxWord     = 200
)

// A Command says what applies to every command that begins with its words.
type Command struct {
	Argv []string `json:"argv"`
	// A command is light unless it is marked.
	Heavy bool `json:"heavy,omitempty"`
	// TimeoutSeconds is how long one run may take; 0 is the build's own limit.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// An Entry is the profile of one branch of one repository.
type Entry struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"` // "" for a detached HEAD
	Commit     string `json:"commit"` // the commit it was made at
	// Files are those it was drawn from, each with git's hash of it there.
	Files    map[string]string `json:"files"`
	Commands []Command         `json:"commands"`
}

// A Document is the file of a project.
type Document struct {
	SchemaVersion int     `json:"schema_version"`
	Profiles      []Entry `json:"profiles"`
}

// Path is the profile of the project whose folder this is.
func Path(folder string) string { return filepath.Join(folder, "legatus", "profile.json") }

// Load reads a project's profiles; with no file there are none. A file that
// cannot be used is an error and is never written over: a person may have
// edited it.
func Load(folder string) (Document, error) {
	d := Document{SchemaVersion: 1}
	data, err := os.ReadFile(Path(folder))
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	} else if err != nil {
		return d, err
	}
	bad := func(why any) (Document, error) {
		return d, fmt.Errorf("the profile %s cannot be used: %v; correct it, or remove it to have it drafted again", Path(folder), why)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // a mistyped "heavy" must not pass for light
	if err := dec.Decode(&d); err != nil {
		return bad(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return bad("there is more after its end")
	}
	if d.SchemaVersion != 1 {
		return bad("its schema_version is not 1")
	}
	for i, e := range d.Profiles {
		if err := Check(e.Commands); err != nil {
			return bad(fmt.Sprintf("profile %d, of %s: %v", i+1, tool.Quoted(e.Repository), err))
		}
	}
	return d, nil
}

// Keep puts an entry in a project's profile in place of the one of its
// repository and branch. It is written and not committed.
func Keep(folder string, entry Entry) error {
	d, err := Load(folder)
	if err != nil {
		return err
	}
	d.Profiles = slices.DeleteFunc(d.Profiles, func(e Entry) bool { return e.Repository == entry.Repository && e.Branch == entry.Branch })
	d.Profiles = append(d.Profiles, entry)
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(Path(folder)), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(Path(folder), append(data, '\n'), 0o644)
}

// Check says why commands cannot be those of a profile.
func Check(commands []Command) error {
	if len(commands) > maxCommands {
		return fmt.Errorf("it has more than %d commands", maxCommands)
	}
	seen := map[string]bool{}
	for _, c := range commands {
		if len(c.Argv) == 0 || len(c.Argv) > maxWords {
			return fmt.Errorf("a command has from 1 to %d words", maxWords)
		}
		for _, word := range c.Argv {
			if word == "" || len(word) > maxWord || strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsPrint(r) }) {
				return fmt.Errorf("a word of a command is one to %d printed characters", maxWord)
			}
		}
		key := strings.Join(c.Argv, "\x00")
		if seen[key] {
			return fmt.Errorf("the command %s is there twice", tool.Quoted(strings.Join(c.Argv, " ")))
		}
		seen[key] = true
		if c.TimeoutSeconds < 0 || c.TimeoutSeconds > MostSeconds {
			return fmt.Errorf("timeout_seconds is from 0 to %d", MostSeconds)
		}
	}
	return nil
}

// Match is what applies to a command: the entry with the most words that the
// command begins with, or a light command with no limit of its own.
func Match(commands []Command, argv []string) Command {
	var best Command
	for _, c := range commands {
		if len(c.Argv) > len(best.Argv) && len(c.Argv) <= len(argv) && slices.Equal(c.Argv, argv[:len(c.Argv)]) {
			best = c
		}
	}
	return best
}

// Heavy reports whether a command waits for a slot before it runs.
func Heavy(commands []Command, argv []string) bool { return Match(commands, argv).Heavy }

// Limit is how long one run of a command may take: what the profile says, else
// otherwise.
func Limit(commands []Command, argv []string, otherwise time.Duration) time.Duration {
	if s := Match(commands, argv).TimeoutSeconds; s > 0 {
		return time.Duration(s) * time.Second
	}
	return otherwise
}

// Branch is the branch a repository has checked out, "" for a detached HEAD.
func Branch(ctx context.Context, repo string) string {
	// Not --short: with a tag of the same name it answers heads/<name>.
	out, err := tool.GitRead(ctx, repo, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
}

// The states of the profile that a build looks for.
const (
	Missing = iota
	OutOfDate
	Current
)

// A Found is the profile a build of a commit has.
type Found struct {
	State   int
	Entry   Entry    // of a current one
	Changed []string // of one that is out of date
	// Of a missing one: there is an entry under the branch's name that is not of
	// this branch.
	Stale bool
}

// Find is the profile of a branch of a repository for a build of commit: that
// of the branch, and with none that of the branch it left, while the files it
// was drawn from have the same hashes. The entry's Branch says whose it is.
//
// The entry of a branch's name is its own, and the hashes alone decide whether
// it is current: an amend or a rebase changes nothing. Where a name says
// nothing, of a build's branch, whose number is used again, and of a detached
// HEAD, it is its own only while the commit it was made at is in the history of
// commit. merged is "", or what is checked out when the build goes on from a
// build's branch, and then an entry that is in its history is not the branch's
// own: it was made for an earlier branch of that number, which is merged. One
// under the branch's name that is not its own is not used at all.
//
// Git does not record which branch one left. It is taken to be, among those
// whose profile still matches, the one whose tip lacks the fewest commits of
// commit; of those alike, the one with the fewest commits of its own. A branch
// made from this one can look the same, so who uses the answer names it.
func (d Document) Find(ctx context.Context, repo, repository, branch, commit, merged string) (Found, error) {
	var own, others []Entry
	stale := false
	for _, e := range d.Profiles {
		switch {
		case e.Repository != repository:
		case e.Branch != branch:
			others = append(others, e)
		case named(branch), within(ctx, repo, e.Commit, commit) && (merged == "" || !within(ctx, repo, e.Commit, merged)):
			own = append(own, e)
		default:
			stale = true
		}
	}
	candidates := own
	if len(own) == 0 {
		candidates = others
	}
	out := Found{}
	var nearest []int
	for _, e := range candidates {
		changed, err := Changed(ctx, repo, commit, e.Files)
		if err != nil {
			return Found{}, err
		}
		if len(changed) > 0 {
			if out.State == Missing {
				out = Found{State: OutOfDate, Changed: changed}
			}
			continue
		}
		far := distance(ctx, repo, tip(ctx, repo, e), commit)
		if order := slices.Compare(far, nearest); out.State != Current || order < 0 || order == 0 && e.Branch < out.Entry.Branch {
			out, nearest = Found{State: Current, Entry: e}, far
		}
	}
	out.Stale = out.State == Missing && stale
	return out, nil
}

// BuildBranch begins the name of a build's branch, which a number ends.
const BuildBranch = "forma/build-"

// named reports whether a branch's name says which branch it is: not that of a
// detached HEAD, and not that of a build's branch.
func named(branch string) bool {
	number, build := strings.CutPrefix(branch, BuildBranch)
	return branch != "" && !(build && number != "" && strings.Trim(number, "0123456789") == "")
}

// within reports whether git can tell that of is in the history of commit.
func within(ctx context.Context, repo, of, commit string) bool {
	_, err := tool.GitRead(ctx, repo, nil, "merge-base", "--is-ancestor", "--end-of-options", of, commit)
	return err == nil
}

// tip is where the branch of an entry stands now. With no such branch, or a
// build's branch of that name that does not hold the entry's commit, it is that
// commit.
func tip(ctx context.Context, repo string, e Entry) string {
	if e.Branch != "" {
		out, err := tool.GitRead(ctx, repo, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+e.Branch+"^{commit}")
		if at := strings.TrimSpace(string(out)); err == nil && (named(e.Branch) || within(ctx, repo, e.Commit, at)) {
			return at
		}
	}
	return e.Commit
}

// distance is how many commits of to are not in from, then how many of from
// are not in to; the most there is when that cannot be told.
func distance(ctx context.Context, repo, from, to string) []int {
	unknown := []int{math.MaxInt, math.MaxInt}
	out, err := tool.GitRead(ctx, repo, nil, "rev-list", "--left-right", "--count", "--end-of-options", from+"..."+to)
	if err != nil {
		return unknown
	}
	var theirs, ours int
	if _, err := fmt.Sscan(string(out), &theirs, &ours); err != nil {
		return unknown
	}
	return []int{ours, theirs}
}

// Added are the build files of a commit that were not there to draw from when
// an entry was made: those a draft was not given for its limits were there. With
// the entry's commit gone, they are those it was not drawn from. They do not
// make it out of date: a build only says that they are there.
func Added(ctx context.Context, repo, commit string, e Entry) ([]string, error) {
	all, err := list(ctx, repo, commit)
	if err != nil {
		return nil, err
	}
	offered := map[string]bool{}
	if then, err := list(ctx, repo, e.Commit); err == nil {
		for _, f := range buildFiles(then) {
			offered[f.path] = true
		}
	}
	var out []string
	for _, f := range buildFiles(all) {
		if _, drawn := e.Files[f.path]; !drawn && !offered[f.path] {
			out = append(out, f.path)
		}
	}
	return out, nil
}

// Changed are the files that do not have these hashes at a commit.
func Changed(ctx context.Context, repo, commit string, files map[string]string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	tree, err := list(ctx, repo, commit)
	if err != nil {
		return nil, err
	}
	have := map[string]string{}
	for _, f := range tree {
		have[f.path] = f.hash
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if have[name] != files[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

type file struct{ path, hash string }

// list is the files of a commit. A link and a submodule are none.
func list(ctx context.Context, repo, commit string) ([]file, error) {
	out, err := tool.GitRead(ctx, repo, nil, "--no-replace-objects", "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", commit)
	if err != nil {
		return nil, fmt.Errorf("read %s: git ls-tree: %w", tool.Quoted(repo), err)
	}
	var files []file
	for _, entry := range strings.Split(string(out), "\x00") {
		head, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(head)
		if ok && len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") {
			files = append(files, file{name, fields[2]})
		}
	}
	return files, nil
}
