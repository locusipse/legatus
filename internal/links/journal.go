package links

// A change made of several commands is made whole or not at all, though the
// process that makes it may be stopped or killed at any point. What it is
// about to change is written down first. A change that fails is put back at
// once; one that was cut short is put back by the next command that looks at
// the project.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// exclusive runs change while no other lgs changes a project.
func (t Tools) exclusive(ctx context.Context, change func(context.Context) error) error {
	return tool.Exclusive(ctx, t.lockFile(), change)
}

// lockFile is held while anything is written into a design, also by a forma
// that outlives the step that started it.
func (t Tools) lockFile() string { return filepath.Join(t.Home, "work", "apply.lock") }

// A journal is what is known of a change that has not ended.
type journal struct {
	// Version is 0 in a journal written before Proposal was.
	Version int      `json:"version,omitempty"`
	Project Project  `json:"project"`
	Branch  string   `json:"branch"`
	Start   string   `json:"start"`   // HEAD before the change
	Commits []string `json:"commits"` // that its commands made
	Asked   string   `json:"asked"`   // names the file that says it was made
	// Proposal is the name of the one the change accepts, "" until there is
	// one. forma's commit of it has the name in its subject.
	Proposal string `json:"proposal,omitempty"`
	// Nodes are those the change edits. Folders are the node folders of the
	// graph, and Ignored the files of it git ignored, before the change.
	Nodes   []string `json:"nodes"`
	Folders []string `json:"folders"`
	Ignored []string `json:"ignored"`
}

// The folder is below work/, whose files are the records of runs.
func (t Tools) journalFile(project string) string {
	return filepath.Join(t.Home, "work", "applying", digest(project)+".json")
}

func (t Tools) save(j journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	file := t.journalFile(j.Project.ID)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, data, 0o600)
}

type transaction struct {
	t Tools
	j journal
}

// transact runs change on the project's folder, whose graph has no
// uncommitted change. When it fails, the graph and HEAD are put back. It is
// called under exclusive. made is what a whole change leaves behind.
func (t Tools) transact(ctx context.Context, p Project, asked any, made done, change func(context.Context, *transaction) error) error {
	if err := clean(ctx, p); err != nil {
		return err
	}
	start, err := head(ctx, p)
	if err != nil {
		return err
	}
	tx := &transaction{t: t, j: journal{Version: 1, Project: p, Branch: branch(ctx, p), Start: start, Commits: []string{}, Asked: digest(asked)}}
	for _, x := range append(slices.Clone(made.Removed), made.Moved...) {
		tx.j.Nodes = append(tx.j.Nodes, x.Node)
	}
	tx.j.Nodes = append(tx.j.Nodes, made.Nodes...)
	before, err := files(ctx, p.Folder, "--cached", "--others")
	if err != nil {
		return err
	}
	for _, f := range before {
		tx.j.Folders = append(tx.j.Folders, nodeOf(f))
	}
	slices.Sort(tx.j.Folders)
	tx.j.Folders = slices.Compact(tx.j.Folders)
	if tx.j.Ignored, err = ignored(ctx, p.Folder); err != nil {
		return err
	}
	// Such a file could not be put back.
	for _, f := range tx.j.Ignored {
		if slices.Contains(tx.j.Nodes, nodeOf(f)) && slices.Contains(formaFiles, filepath.Base(f)) {
			return fmt.Errorf("git ignores %s in %s and no commit holds it: commit it with 'git add --force', then run this again", quoted(f), p.Folder)
		}
	}
	// From here on the file says that the change was made to its end.
	if err := os.Remove(t.doneFile(digest(asked))); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := t.save(tx.j); err != nil {
		return fmt.Errorf("write down what is about to change: %w", err)
	}
	if err := change(ctx, tx); err != nil {
		if _, back := tx.j.restore(ctx, false); back != nil {
			return fmt.Errorf("%w; and %s could not be put back: %v", err, p.Folder, back)
		}
		return errors.Join(err, os.Remove(t.journalFile(p.ID)))
	}
	t.remember(ctx, p, asked, made)
	// One that stays is found to be made, or put back and said.
	_ = os.Remove(t.journalFile(p.ID))
	return nil
}

// step notes the commit a command of the change made, and ends the change when
// this process was asked to stop.
func (tx *transaction) step(ctx context.Context) error {
	now, err := head(ctx, tx.j.Project)
	if err != nil {
		return err
	}
	if now != tx.last() {
		if err := tx.note(now); err != nil {
			return err
		}
	}
	return stopped(ctx)
}

// accepted is step after forma accepted the proposal. forma may take long, and
// an older one commits nothing, so what HEAD holds is noted only when it is
// forma's commit of the proposal, directly on the last noted one.
func (tx *transaction) accepted(ctx context.Context) error {
	p := tx.j.Project
	now, err := head(ctx, p)
	if err != nil {
		return err
	}
	if now != tx.last() && tx.j.accepts(ctx, now) {
		parent, err := git(ctx, p.Folder, "rev-parse", "--verify", now+"^")
		if err != nil {
			return err
		}
		if parent == tx.last() {
			if err := tx.note(now); err != nil {
				return err
			}
		}
	}
	return stopped(ctx)
}

// last is the newest noted commit, or the start.
func (tx *transaction) last() string {
	if n := len(tx.j.Commits); n > 0 {
		return tx.j.Commits[n-1]
	}
	return tx.j.Start
}

func (tx *transaction) note(commit string) error {
	tx.j.Commits = append(tx.j.Commits, commit)
	return tx.t.save(tx.j)
}

func stopped(ctx context.Context) error {
	if tool.Stopped(ctx) {
		return errors.New("it was stopped")
	}
	return nil
}

func branch(ctx context.Context, p Project) string {
	name, err := git(ctx, p.Folder, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "" // detached
	}
	return name
}

// The messages of the commits a change makes, beside forma's of the proposal:
// forma's for a link, and those of this package.
var ourMessage = regexp.MustCompile(`^(Link .+ to .+ of .+|Move a link record|Move [0-9]+ link records|` +
	`Remove the broken link of .+ to .+|` + catchUpMessage + `|` + answersMessage + `)$`)

// forma's commit of a proposal of this package, for a journal that does not
// name it.
var unnamedAccept = regexp.MustCompile(`^Accept: lgs-[0-9a-f]{12}$`)

// ours reports whether a commit that was not noted reads as one of a change.
func (j journal) ours(ctx context.Context, commit string) bool {
	subject, files := read(ctx, j.Project, commit)
	if ourMessage.MatchString(subject) {
		return !slices.ContainsFunc(files, func(f string) bool { return !strings.HasPrefix(f, graph+"/") })
	}
	return j.Version > 0 && j.accepts(ctx, commit)
}

// accepts reports whether a commit reads as forma's of the change's proposal:
// its subject names it, and it holds nothing the change does not cover.
func (j journal) accepts(ctx context.Context, commit string) bool {
	subject, files := read(ctx, j.Project, commit)
	named := j.Proposal != "" && subject == "Accept: "+j.Proposal
	if j.Version == 0 {
		named = unnamedAccept.MatchString(subject)
	}
	return named && !slices.ContainsFunc(files, func(f string) bool { return !j.covers(f) })
}

// read gives the subject and the files of a commit, neither when it has no
// file or cannot be read.
func read(ctx context.Context, p Project, commit string) (string, []string) {
	subject, err := git(ctx, p.Folder, "log", "-1", "--format=%s", commit)
	if err != nil {
		return "", nil
	}
	out, err := git(ctx, p.Folder, "diff-tree", "--no-commit-id", "--name-only", "-r", "-z", commit)
	if err != nil || out == "" {
		return "", nil
	}
	return subject, split(out)
}

var errForeign = errors.New("another commit was made there meanwhile")

// What restore did.
type restored struct {
	changed, stashed bool
	// kept is the ref that holds a removed commit that was not noted.
	kept string
}

// removed is where the refs of such commits are.
const removed = "refs/lgs/removed/"

// restore puts the graph and HEAD back to where the change began. Done at once,
// it touches only what the change covers. later means that the process which
// made the change is gone: what is not committed may then be a person's, so it
// is stashed and not thrown away, and a history that holds nothing of the
// change is left alone. A commit that was not noted may
// then be a person's too, made by the same command: it is kept under a ref.
func (j journal) restore(ctx context.Context, later bool) (done restored, err error) {
	p := j.Project
	if now := branch(ctx, p); now != j.Branch {
		return done, fmt.Errorf("the change began on %q, and the folder is on %q", j.Branch, now)
	}
	at, err := head(ctx, p)
	if err != nil {
		return done, err
	}
	unnoted := ""
	if at != j.Start {
		if _, err := git(ctx, p.Folder, "merge-base", "--is-ancestor", j.Start, at); err != nil {
			if later {
				return done, nil
			}
			return done, errForeign
		}
		list, err := git(ctx, p.Folder, "rev-list", "--reverse", j.Start+".."+at)
		if err != nil {
			return done, err
		}
		all := strings.Fields(list)
		// n counts the commits of the change, k the noted ones among them.
		n, k := 0, 0
		var passed, trailing bool
	walk:
		for i, c := range all {
			switch {
			case k < len(j.Commits) && c == j.Commits[k]:
				k++
			// Without the proposal's name, forma's commit of it was never
			// noted: the noted one of this package follows it, or none does.
			case j.Version == 0 && !passed && !trailing && j.accepts(ctx, c) &&
				(k == len(j.Commits) || i+1 < len(all) && all[i+1] == j.Commits[k]):
				passed, unnoted = true, c
			// The last command may have committed and not returned.
			case k == len(j.Commits) && !trailing && j.ours(ctx, c):
				trailing, unnoted = true, c
			default:
				break walk
			}
			n++
		}
		if n != len(all) {
			if n == 0 && later {
				return done, nil
			}
			return done, errForeign
		}
	}
	added, err := j.added(ctx)
	if err != nil {
		return done, err
	}
	left, err := j.left(ctx, added)
	if err != nil {
		return done, err
	}
	// Staged, new files are stashed with the rest, whatever git ignores.
	if later {
		fresh, err := files(ctx, p.Folder, "--others", "--exclude-standard")
		if err != nil {
			return done, err
		}
		if fresh = append(fresh, left...); len(fresh) > 0 {
			if _, err := git(ctx, p.Folder, append([]string{"add", "--force", "--"}, literal(fresh)...)...); err != nil {
				return done, err
			}
		}
	}
	dirty, err := git(ctx, p.Folder, "status", "--porcelain", "--untracked-files=all", "--", graph)
	if err != nil {
		return done, err
	}
	if at == j.Start && dirty == "" && len(left) == 0 {
		return done, nil
	}
	if later && dirty != "" {
		if _, err := git(ctx, p.Folder, "stash", "push", "--quiet",
			"-m", "lgs: what an interrupted change left", "--", graph); err != nil {
			return done, err
		}
		done.stashed = true
	}
	if later && unnoted != "" {
		if _, err := git(ctx, p.Folder, "update-ref", removed+unnoted, unnoted); err != nil {
			return done, err
		}
		done.kept = removed + unnoted
	}
	var committed []string
	if at != j.Start {
		out, err := git(ctx, p.Folder, "diff", "--name-only", "--no-renames", "-z", j.Start, at, "--", graph)
		if err != nil {
			return done, err
		}
		committed = split(out)
		if _, err := git(ctx, p.Folder, "reset", "--quiet", "--soft", j.Start); err != nil {
			return done, err
		}
	}
	if err := j.checkout(ctx, added, committed, later); err != nil {
		return done, err
	}
	// git clean leaves what git ignores, and a commit taken off leaves it too.
	if err := j.remove(ctx, added); err != nil {
		return done, err
	}
	done.changed = true
	return done, nil
}

// checkout makes the graph what it was at the start: all of it when what was
// not committed is stashed, else the folders of the nodes the change edits and
// added, and the files its commits changed.
func (j journal) checkout(ctx context.Context, added, committed []string, all bool) error {
	touched := []string{graph}
	if !all {
		nodes := slices.Concat(j.Nodes, added)
		// git clean leaves the empty folder of a file it is given beside it.
		touched = slices.DeleteFunc(slices.Clone(committed), func(f string) bool { return slices.Contains(nodes, nodeOf(f)) })
		for _, node := range nodes {
			touched = append(touched, graph+"/"+node)
		}
	}
	if len(touched) == 0 {
		return nil
	}
	folder, paths := j.Project.Folder, literal(touched)
	if _, err := git(ctx, folder, append([]string{"reset", "--quiet", j.Start, "--"}, paths...)...); err != nil {
		return err
	}
	// git checkout refuses a path that the start does not hold.
	held, err := git(ctx, folder, append([]string{"ls-files", "-z", "--"}, paths...)...)
	if err != nil {
		return err
	}
	if held != "" {
		if _, err := git(ctx, folder, append([]string{"checkout", "--quiet", "--"}, literal(split(held))...)...); err != nil {
			return err
		}
	}
	_, err = git(ctx, folder, append([]string{"clean", "--quiet", "-fd", "--"}, paths...)...)
	return err
}

// remove takes away the ignored files of the change, with the folders that
// this empties.
func (j journal) remove(ctx context.Context, added []string) error {
	left, err := j.left(ctx, added)
	if err != nil {
		return err
	}
	root := filepath.Join(j.Project.Folder, graph)
	for _, f := range left {
		file := filepath.Join(j.Project.Folder, filepath.FromSlash(f))
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// Removing a folder that holds something fails.
		for dir := filepath.Dir(file); dir != root && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
		}
	}
	return nil
}

// Recover puts back what a change to the project with the ID left half made
// when its process was killed. It returns what to tell the person, "" when
// there was nothing to put back, and waits for a change that still runs.
func (t Tools) Recover(ctx context.Context, id string) (string, error) {
	_, half := os.Stat(t.journalFile(id))
	if _, owed := os.Stat(t.owedFile(id)); errors.Is(half, fs.ErrNotExist) && errors.Is(owed, fs.ErrNotExist) {
		return "", nil
	}
	var note string
	err := t.exclusive(ctx, func(ctx context.Context) (err error) {
		note, err = t.recovered(ctx, id)
		return err
	})
	return note, err
}

// RecoverAll is Recover for every project that a change left half made. A
// project that cannot be read as it is cannot be named either.
func (t Tools) RecoverAll(ctx context.Context) (notes []string, err error) {
	left, err := filepath.Glob(filepath.Join(filepath.Dir(t.journalFile("")), "*.json"))
	if err != nil {
		return nil, err
	}
	for _, file := range left {
		var j journal
		data, failed := os.ReadFile(file)
		if errors.Is(failed, fs.ErrNotExist) {
			continue // its change ended meanwhile
		}
		if failed == nil {
			failed = json.Unmarshal(data, &j)
		}
		note := ""
		if failed == nil {
			note, failed = t.Recover(ctx, j.Project.ID)
		}
		if note != "" {
			notes = append(notes, note)
		}
		err = errors.Join(err, failed)
	}
	return notes, err
}

// recovered is Recover under exclusive.
func (t Tools) recovered(ctx context.Context, id string) (string, error) {
	note, err := t.putBack(ctx, id)
	if err != nil {
		return "", err
	}
	wrote, err := t.writeOwed(ctx, id)
	if wrote && note == "" {
		note = "the specs that a change to the design left unwritten are written now"
	}
	return note, err
}

func (t Tools) putBack(ctx context.Context, id string) (string, error) {
	file := t.journalFile(id)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var j journal
	if err := json.Unmarshal(data, &j); err != nil {
		return "", fmt.Errorf("unrecognized record of a change, %s: %w", file, err)
	}
	if _, err := os.Stat(t.doneFile(j.Asked)); err == nil {
		return "", os.Remove(file)
	}
	back, err := j.restore(ctx, true)
	if err != nil {
		return "", fmt.Errorf("a change to project %s was cut short and cannot be put back (%w): look at what follows commit %s in %s, then delete %s",
			quoted(j.Project.Name), err, short(j.Start), j.Project.Folder, file)
	}
	if err := os.Remove(file); err != nil {
		return "", err
	}
	if !back.changed {
		return "", nil
	}
	note := fmt.Sprintf("a change to project %s was cut short: it is as it was before the change", quoted(j.Project.Name))
	if back.kept != "" {
		note += fmt.Sprintf("; a commit not noted as the change's was taken off and is kept at %s ('git cherry-pick %s' brings it back)", back.kept, back.kept)
	}
	if back.stashed {
		note += "; what was not committed in its graph is kept in 'git stash list' in " + j.Project.Folder
	}
	return note, nil
}
