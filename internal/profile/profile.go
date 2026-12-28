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
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// The limits of what a profile says.
const (
	// MostSeconds is the most one command may be given: a step of a build that
	// runs commands lasts an hour at most.
	MostSeconds = 3600
	maxCommands = 40
	maxWords    = 30
	maxWord     = 200
)

// Heavy is the pool a heavy command takes a place of.
const Heavy = "heavy"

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

// Limit is how long one run of a command may take: what the profile says, else
// otherwise.
func Limit(commands []Command, argv []string, otherwise time.Duration) time.Duration {
	if s := Match(commands, argv).TimeoutSeconds; s > 0 {
		return time.Duration(s) * time.Second
	}
	return otherwise
}

// Uses is what a step that runs these commands takes of Centurion's pools: a
// place of the pool "heavy" when one of them is heavy, else nothing. It is not
// sent: the Centurion this is built for has no pools.
func Uses(commands []Command, run [][]string) map[string]int {
	if slices.ContainsFunc(run, func(argv []string) bool { return Match(commands, argv).Heavy }) {
		return map[string]int{Heavy: 1}
	}
	return nil
}

// Branch is the branch a repository has checked out, "" for a detached HEAD.
func Branch(ctx context.Context, repo string) string {
	out, err := tool.GitRead(ctx, repo, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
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
}

// Find is the profile of a branch of a repository for a build of commit: that
// of the branch, and with none that of the branch it left, while the files it
// was drawn from have the same hashes. Git does not record which branch one
// left: it is taken to be the one whose profile was made nearest in commit's
// history among those that still match.
func (d Document) Find(ctx context.Context, repo, repository, branch, commit string) (Found, error) {
	var own, others []Entry
	for _, e := range d.Profiles {
		switch {
		case e.Repository != repository:
		case e.Branch == branch:
			own = append(own, e)
		default:
			others = append(others, e)
		}
	}
	candidates := own
	if len(own) == 0 {
		candidates = others
	}
	out, nearest := Found{}, math.MaxInt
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
		if far := distance(ctx, repo, e.Commit, commit); out.State != Current || far < nearest {
			out, nearest = Found{State: Current, Entry: e}, far
		}
	}
	return out, nil
}

// distance is how many commits of to are not in the history it shares with
// from, the most there is when that cannot be told.
func distance(ctx context.Context, repo, from, to string) int {
	base, err := tool.GitRead(ctx, repo, nil, "merge-base", "--end-of-options", from, to)
	if err != nil {
		return math.MaxInt
	}
	out, err := tool.GitRead(ctx, repo, nil, "rev-list", "--count", strings.TrimSpace(string(base))+".."+to)
	if err != nil {
		return math.MaxInt
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return math.MaxInt
	}
	return n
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
