package links

// The change of the design that follows from an answered question: a
// model drafts it, forma tries it, a person accepts it. A decision
// that cites the question is part of it, and is how the design says that the
// answer was followed.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// maxAnswers is how many answers one draft follows; the others are the next
// one's. maxNodes is what it is given of their nodes, in bytes.
const (
	maxAnswers = 5
	maxNodes   = 100000
)

const answersMessage = "Follow the answers to the questions of a build"

// Answers are the answered questions whose change is not made, with the nodes
// they are about.
type Answers struct {
	Label     string   `json:"label"`
	Project   Project  `json:"project"`
	Questions []Asked  `json:"questions"`
	Nodes     []UsedBy `json:"nodes"`
	LeftOut   []string `json:"left_out"`       // the nodes that are too large for the draft
	More      int      `json:"more,omitempty"` // the answers that the next draft follows
	All       []Asked  `json:"-"`              // Questions and those
	Digest    string   `json:"digest"`
}

// Unfollowed are the answered questions about the units, all of them when units
// is nil, whose change is not made, the oldest first.
func Unfollowed(all []Asked, units []string) (out []Asked) {
	for _, a := range all {
		if a.Unfollowed() && !TooLong(a) && (units == nil || slices.ContainsFunc(a.About, func(name string) bool { return slices.Contains(units, name) })) {
			out = append(out, a)
		}
	}
	return out
}

// Answers reads what a draft is made from.
func (t Tools) Answers(ctx context.Context, ref string, units []string) (Answers, error) {
	return t.answers(ctx, ref, units, t.Answered)
}

func (t Tools) answers(ctx context.Context, ref string, units []string, list func(context.Context, Project) ([]Asked, error)) (Answers, error) {
	out := Answers{Questions: []Asked{}, Nodes: []UsedBy{}}
	p, err := t.project(ctx, ref)
	if err != nil {
		return out, err
	}
	out.Project, out.Label = p, quoted(p.Name)
	all, err := list(ctx, p)
	if err != nil {
		return out, err
	}
	all = Unfollowed(all, units)
	if len(all) == 0 {
		return out, nil
	}
	out.Questions = all[:min(len(all), maxAnswers)]
	out.All, out.More = all, len(all)-len(out.Questions)
	if err := clean(ctx, p); err != nil {
		return out, err
	}
	var ids []string
	for _, q := range out.Questions {
		ids = append(ids, q.Nodes...)
	}
	if out.Nodes, out.LeftOut, err = t.usedBy(ctx, p, ids, maxNodes); err != nil {
		return out, err
	}
	out.Digest = digest(out)
	return out, nil
}

// An AnswerDraft is what a model drafted for the answers with Digest.
type AnswerDraft struct {
	Draft
	Units []string `json:"units"` // as Answers was asked
	Node  string   `json:"node"`  // what must be green with the change; "" is the project
}

// oneLine is a text that is one line of a drop.
func oneLine(s string) string { return line(s, len(s)) }

// first is the first line of a text.
func first(text string) string {
	head, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return oneLine(head)
}

// maxShown is what one question may take of the question that accepts a draft,
// so that five fit beside the edits.
const maxShown = 2000

// worded is the first line of a question, called what it is: it may read like a
// decision.
func worded(a Asked) string {
	switch head := first(a.Text); {
	case head == "":
		return "Question: " + a.Name
	case strings.Contains(strings.TrimSpace(a.Text), "\n"):
		return "Question (its first line): " + head
	default:
		return "Question: " + head
	}
}

// shown is a question as the person who accepts its draft reads it.
func shown(a Asked) string {
	return fmt.Sprintf("\n%s\n  Decided: %s\n  About: %s\n", worded(a), oneLine(a.Answer), strings.Join(a.About, ", "))
}

// TooLong reports whether an answered question cannot be shown whole beside
// others, so that no draft follows it.
func TooLong(a Asked) bool { return len(shown(a)) > maxShown }

// decisions are the edits that write each answer down as a decision that cites
// its question, the drop that states them, and where.
func (a Answers) decisions(product string) (text string, edits []Edit, said []statement) {
	var lines []string
	for i, q := range a.Questions {
		label, answer := fmt.Sprintf("@answer-%d", i+1), oneLine(q.Answer)
		lines = append(lines, "The answer to "+q.Name+": "+answer)
		words := worded(q) + "\n\nDecided: " + answer + "\n"
		edits = append(edits, Edit{Op: "add", Node: label, Text: &words, Manifest: map[string]any{
			"kind": "decision", "name": strings.ReplaceAll(q.Name, ".", "-") + "-" + q.ID[max(len(q.ID)-8, 0):] + "-answer", "parent": product, "about": q.Nodes,
			"cites": []map[string]string{{"ref": q.ID}}}})
		said = append(said, statement{Node: label, Part: "node", First: i + 1, Last: i + 1, Words: answer})
	}
	return strings.Join(lines, "\n"), edits, said
}

func (a Answers) summary(x AnswerDraft, rows []string) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Change the design of %s to follow what was decided.\n", a.Label)
	for _, q := range a.Questions {
		s.WriteString(shown(q))
	}
	if a.More > 0 {
		fmt.Fprintf(&s, "\n%s not in this change: the next draft follows what is left, before the build is planned.\n",
			plural(a.More, "more answered question is", "more answered questions are"))
	}
	s.WriteString("\nEach answer becomes a decision, which the specs of those units hold.\n")
	if len(rows) == 0 {
		s.WriteString("No other edit is proposed.\n")
	} else {
		fmt.Fprintf(&s, "Edits, drafted by a model and checked by forma:\n%s\n", strings.Join(rows, "\n"))
	}
	if len(a.LeftOut) > 0 {
		fmt.Fprintf(&s, "Too large for a model, so it was not shown them and does not edit them: %s\n", line(strings.Join(a.LeftOut, ", "), 2000))
	}
	fmt.Fprintf(&s, "Why, in the model's words: %s\n", line(x.Why, 2000))
	fmt.Fprintf(&s, "\nWhat will change, in %s only: this change set is accepted and committed, and the specs are written again.\n"+
		"The units it touches are then built again.\n", a.Project.Folder)
	s.WriteString("\nApproving does this. Rejecting changes nothing and builds nothing; a reason asks for another draft.")
	return s.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Blocked fails when no draft for the answers could be made a change of the
// project as it is, so that none is paid for. It tries the decisions alone, so
// a spec that only the edits of a draft touch is looked at with the draft.
func (t Tools) Blocked(ctx context.Context, a Answers) error {
	change, err := t.answering(ctx, a, AnswerDraft{}, nil)
	if err != nil {
		return err
	}
	change.Green = nil
	tried, err := t.design(ctx, "try", a.Project, change)
	var no *refusal
	switch {
	case errors.As(err, &no) && no.Kind == refusedEdits:
		return nil // the edits of a draft may mend it
	case errors.As(err, &no):
		return errors.New("forma refuses it: " + line(no.Why, 2000))
	case err != nil:
		return err
	}
	change.Graph = tried.Graph
	return t.theirs(ctx, a.Project, change, tried.Specs)
}

// checkAnswers is what code and forma say of a draft before a person sees it.
// change is what forma is then asked to apply.
func (t Tools) checkAnswers(ctx context.Context, x AnswerDraft) (a Answers, change designChange, _ Checked, _ error) {
	a, err := t.Answers(ctx, x.Project, x.Units)
	if err != nil {
		return a, change, Checked{}, err
	}
	if a.Digest != x.Digest {
		// A build that was open before lgs drafted what others asked read those
		// of lgs alone, and did not count what was left.
		old, err := t.answers(ctx, x.Project, x.Units, t.Asked)
		if old.More, old.Digest = 0, ""; err == nil && len(old.Questions) > 0 {
			if old.Digest = digest(old); old.Digest == x.Digest {
				a = old
			}
		}
	}
	if len(a.Questions) == 0 || a.Digest != x.Digest {
		return a, change, Checked{Refused: changed, Stale: true}, nil
	}
	edits, rows, err := editsOf(a.Nodes, x.Edits, "which is no node of a question")
	if err != nil {
		return a, change, Checked{Refused: err.Error()}, nil
	}
	change, err = t.answering(ctx, a, x, edits)
	if err != nil {
		return a, change, Checked{}, err
	}
	tried, err := t.design(ctx, "try", a.Project, change)
	var no *refusal
	if errors.As(err, &no) {
		// Only the edits are the draft's: the next would be refused too.
		return a, change, Checked{Refused: "forma refuses it: " + line(no.Why, 2000), Stale: no.Kind != refusedEdits}, nil
	}
	if err != nil {
		return a, change, Checked{}, err
	}
	change.Graph, change.Green = tried.Graph, nil
	if err := buildable(tried.Green); err != nil {
		return a, change, Checked{Refused: "forma refuses it: " + line(err.Error(), 2000)}, nil
	}
	// Applied, it writes these specs: one that the person changed is theirs.
	if err := t.theirs(ctx, a.Project, change, tried.Specs); err != nil {
		return a, change, Checked{Refused: err.Error(), Stale: true}, nil
	}
	summary := a.summary(x, rows)
	if len(summary) > maxSummary {
		return a, change, Checked{Refused: "it is too long to show whole: change less"}, nil
	}
	return a, change, Checked{OK: true, Summary: summary}, nil
}

// answering is the change of the design that a draft makes: each answer as a
// decision that cites its question, and the edits of the draft.
func (t Tools) answering(ctx context.Context, a Answers, x AnswerDraft, edits []Edit) (designChange, error) {
	var product string
	err := t.copied(ctx, a.Project, func(folder string) error {
		nodes, err := t.nodes(ctx, a.Project, folder)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(nodes, func(n readNode) bool { return n.Kind == "product" })
		if i < 0 {
			return errors.New("forma shows no product of the graph")
		}
		product = nodes[i].ID
		return nil
	})
	if err != nil {
		return designChange{}, err
	}
	text, decided, said := a.decisions(product)
	return designChange{Name: "lgs-" + digest(x)[:12], Text: whyAnswers(x), Undo: "cheap", Edits: append(decided, edits...),
		From: &stating{Text: text + "\n", Statements: said}, Specs: true, Green: &x.Node, Message: answersMessage}, nil
}

// buildable fails when the design lacks something that a draft can mend: an
// error or a gap, as green says it. What is open there is not the draft's.
func buildable(green []byte) error {
	var g struct {
		Missing *struct {
			Errors []string `json:"errors"`
			Gaps   []struct {
				File    string `json:"file"`
				Message string `json:"message"`
			} `json:"gaps"`
		} `json:"missing"`
	}
	if json.Unmarshal(green, &g) != nil || g.Missing == nil {
		return errors.New("unrecognized answer of forma change try about what is green")
	}
	lacks := g.Missing.Errors
	for _, gap := range g.Missing.Gaps {
		lacks = append(lacks, gap.File+": "+gap.Message)
	}
	if len(lacks) > 0 {
		return errors.New("the design would not be green: " + strings.Join(lacks, "; "))
	}
	return nil
}

// theirs fails when one of the files that the change writes differs in the
// project's folder from its last commit and from what the change writes: it is
// the person's work. forma apply takes a file that holds what it writes.
func (t Tools) theirs(ctx context.Context, p Project, change designChange, files []string) error {
	var left []string
	for _, file := range files {
		status, err := git(ctx, p.Folder, append([]string{"status", "--porcelain", "--ignored", "--untracked-files=all", "--"}, literal([]string{file})...)...)
		if err != nil {
			return err
		}
		if status != "" {
			left = append(left, file)
		}
	}
	if len(left) == 0 {
		return nil
	}
	// What it writes is seen by making it in a copy of what is committed.
	var other []string
	err := t.copied(ctx, p, func(folder string) error {
		if _, err := t.designIn(ctx, homeOf(folder), "apply", p, change); err != nil {
			return fmt.Errorf("a change of the design writes %s in %s, and what is there is not committed: whether it is what the change writes "+
				"cannot be seen, as the change could not be made in a copy (%s): commit or restore it, then run the command again",
				line(strings.Join(left, ", "), 1000), p.Folder, line(err.Error(), 600))
		}
		for _, file := range left {
			wrote, gone := os.ReadFile(filepath.Join(folder, file))
			there, none := os.ReadFile(filepath.Join(p.Folder, file))
			if (gone == nil) != (none == nil) || !bytes.Equal(wrote, there) {
				other = append(other, file)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(other) > 0 {
		return mine(p, other)
	}
	return nil
}

func mine(p Project, files []string) error {
	return fmt.Errorf("a change of the design writes %s in %s, and what is there is not committed: commit or restore it, then run the command again",
		line(strings.Join(files, ", "), 1000), p.Folder)
}

func whyAnswers(x AnswerDraft) string {
	if w := line(x.Why, 2000); w != "" {
		return w
	}
	return "Follows what was decided."
}

// CheckAnswers says whether a draft may be shown. It changes nothing.
func (t Tools) CheckAnswers(ctx context.Context, x AnswerDraft) (Checked, error) {
	_, _, v, err := t.checkAnswers(ctx, x)
	return v, err
}

// A follow is a change that was asked of forma, and the questions it follows.
type follow struct {
	Project Project      `json:"project"`
	Change  designChange `json:"change"`
	Cites   []string     `json:"cites"`
}

// The folder is below work/, whose files are the records of runs.
func (t Tools) followFile(x AnswerDraft) string {
	return filepath.Join(t.Home, "work", "followed", digest(x)+".json")
}

// FollowAnswers applies an approved draft, with its specs. The same draft asked
// again is answered as applied.
func (t Tools) FollowAnswers(ctx context.Context, x AnswerDraft) (out Applied, _ error) {
	err := t.exclusive(ctx, func(ctx context.Context) (err error) {
		out, err = t.followAnswers(ctx, x)
		return err
	})
	return out, err
}

func (t Tools) followAnswers(ctx context.Context, x AnswerDraft) (out Applied, _ error) {
	note, err := t.recovered(ctx, x.Project)
	if err != nil {
		return Applied{Why: line(err.Error(), 2000)}, nil
	}
	defer func() { out.Note = note }()
	if t.followedBefore(ctx, x) {
		return Applied{Applied: true}, nil
	}
	a, change, v, err := t.checkAnswers(ctx, x)
	switch {
	case err != nil:
		return t.unread(x, err)
	case !v.OK:
		if v.Stale && t.made(ctx, x.Project, x) {
			return Applied{Applied: true}, nil
		}
		return Applied{Why: v.Refused}, nil
	}
	f := follow{Project: a.Project, Change: change}
	for _, q := range a.Questions {
		f.Cites = append(f.Cites, q.ID)
	}
	// Written down first: asked again, the same change is what forma knows.
	data, err := json.Marshal(f)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(t.followFile(x)), 0o700); err == nil {
			err = atomicfile.Write(t.followFile(x), data, 0o600)
		}
	}
	if err == nil {
		err = t.since(ctx, a.Project)
	}
	if err != nil {
		return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
	}
	got, err := t.design(ctx, "apply", a.Project, change)
	switch {
	case err == nil && got.Applied:
		return Applied{Applied: true}, nil
	case err == nil:
		err = fmt.Errorf("forma answered that it did not make the change: look at %s", a.Project.Folder)
	}
	var no *refusal
	switch {
	case errors.As(err, &no) && no.Kind == refusedCutShort:
		// A part of it may be written.
		return Applied{Why: line(no.Why, 2000)}, nil
	case errors.As(err, &no):
		return Applied{Why: "nothing was changed: " + line(no.Why, 2000)}, nil
	case t.follows(ctx, f):
		return Applied{Applied: true}, nil
	}
	return Applied{Why: line(err.Error(), 2000)}, nil
}

// followedBefore reports whether the change of this draft was made: Centurion
// repeats a step when its daemon died while the step ran.
func (t Tools) followedBefore(ctx context.Context, x AnswerDraft) bool {
	var f follow
	data, err := os.ReadFile(t.followFile(x))
	if err != nil || json.Unmarshal(data, &f) != nil {
		return false
	}
	got, err := t.design(ctx, "apply", f.Project, f.Change)
	switch {
	// It may have been made all the same.
	case err != nil:
		return t.follows(ctx, f)
	// Something else was done to what it wrote since: look whether it is there.
	case got.ChangedSince:
		return t.follows(ctx, f)
	}
	return got.Applied
}

// follows reports whether decisions of the design cite every question.
func (t Tools) follows(ctx context.Context, f follow) bool {
	cited, err := t.cited(ctx, f.Project)
	return err == nil && len(f.Cites) > 0 && !slices.ContainsFunc(f.Cites, func(id string) bool { return !cited[id] })
}

// sinceFile holds where a project's design stood before the first change that
// the current build of it applied.
func (t Tools) sinceFile(project string) string {
	return filepath.Join(t.Home, "work", "followed", "since", digest(project)+".json")
}

// since writes that down, once: before the change, so that a stop knows it
// however far forma is with the change.
func (t Tools) since(ctx context.Context, p Project) error {
	file := t.sinceFile(p.ID)
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	from, err := head(ctx, p)
	if err != nil {
		return err
	}
	data, err := json.Marshal(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, data, 0o600)
}

// ForgetMade is for a new build of the project: what an earlier one changed is
// not its own.
func (t Tools) ForgetMade(project string) error {
	if err := os.Remove(t.sinceFile(project)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Made waits, at most limit, for what is being written into a design, and gives
// the commits with which the current build of p followed answers. waiting is
// called when there is something to wait for, waited says there was, and on
// that it has not ended.
func (t Tools) Made(ctx context.Context, p Project, limit time.Duration, waiting func()) (commits []string, waited, on bool, _ error) {
	lock := t.lockFile()
	err := tool.WaitFree(ctx, lock, 0)
	if waited = errors.Is(err, tool.ErrLocked); waited {
		waiting()
		err = tool.WaitFree(ctx, lock, limit)
	}
	if on = errors.Is(err, tool.ErrLocked); !on && err != nil {
		return nil, waited, false, err
	}
	// Read after the wait: what was waited for may have written it.
	var from string
	data, err := os.ReadFile(t.sinceFile(p.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, waited, on, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &from)
	}
	if err != nil {
		return nil, waited, on, err
	}
	list, err := git(ctx, p.Folder, "log", "--format=%h %s", "--grep=^Forma-Change: ", from+"..HEAD")
	if err != nil {
		return nil, waited, on, err
	}
	for _, commit := range strings.Split(list, "\n") {
		if hash, subject, _ := strings.Cut(commit, " "); subject == answersMessage {
			commits = append(commits, hash)
		}
	}
	return commits, waited, on, nil
}

// generated is the folder of the specs in a project's.
const generated = "generated"

// An older lgs made a change and wrote its specs after: those it left unwritten
// are owed, and a file says so. The folder is below work/, whose files are the
// records of runs.
func (t Tools) owedFile(project string) string {
	return filepath.Join(t.Home, "work", "specs", digest(project)+".json")
}

// specs are those that forma wrote in a copy of a project's folder, where they
// differ from the commit it is a copy of. They are staged there.
type specs struct {
	folder, base string
	files        []string
}

func specsOf(ctx context.Context, folder, base string) (specs, error) {
	out := specs{folder: folder, base: base}
	if _, err := git(ctx, folder, "add", "--all"); err != nil {
		return out, err
	}
	list, err := git(ctx, folder, "diff", "--cached", "--name-only", "--no-renames", "-z", base, "--", generated)
	out.files = split(list)
	return out, err
}

// theirs says which of the files differ in the project's folder from its last
// commit. Those that hold what forma wrote already are given; for any other it
// answers with an error to show, as it is the person's work.
func (s specs) theirs(ctx context.Context, p Project) (written []string, changed, err error) {
	var other []string
	for _, file := range s.files {
		left, err := git(ctx, p.Folder, append([]string{"status", "--porcelain", "--ignored", "--untracked-files=all", "--"}, literal([]string{file})...)...)
		if err != nil {
			return nil, nil, err
		}
		if left == "" {
			continue
		}
		wrote, gone := os.ReadFile(filepath.Join(s.folder, file))
		there, none := os.ReadFile(filepath.Join(p.Folder, file))
		if (gone == nil) == (none == nil) && bytes.Equal(wrote, there) {
			written = append(written, file)
		} else {
			other = append(other, file)
		}
	}
	if len(other) > 0 {
		changed = mine(p, other)
	}
	return written, changed, nil
}

// writeOwed writes the specs of a project that are owed and commits them. forma
// writes them in a copy of what is committed, so that nothing else that is in
// the folder is read, written over or committed. It reports whether any was
// committed.
func (t Tools) writeOwed(ctx context.Context, id string) (committed bool, _ error) {
	file := t.owedFile(id)
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	p, err := t.project(ctx, id)
	if err != nil {
		return false, err
	}
	err = t.copied(ctx, p, func(folder string) error {
		base, err := head(ctx, Project{Folder: folder})
		if err != nil {
			return err
		}
		if _, err := t.forma(ctx, nil, "spec", folder); err != nil {
			return err
		}
		specs, err := specsOf(ctx, folder, base)
		if err != nil || len(specs.files) == 0 {
			return err
		}
		written, changed, err := specs.theirs(ctx, p)
		if err = errors.Join(err, changed); err != nil {
			return err
		}
		if err := specs.apply(ctx, p, written); err != nil {
			return err
		}
		if _, err := git(ctx, p.Folder, append([]string{"update-index", "--add", "--remove", "--"}, specs.files...)...); err != nil {
			return err
		}
		_, err = git(ctx, p.Folder, append([]string{"commit", "--quiet", "--no-verify", "-m", "Write the specs", "--"}, literal(specs.files)...)...)
		committed = err == nil
		return err
	})
	if err != nil {
		return false, err
	}
	return committed, os.Remove(file)
}

// apply makes the files in the project's folder what they are in the copy, but
// those that are so already. git refuses all when one was changed meanwhile.
func (s specs) apply(ctx context.Context, p Project, written []string) error {
	left := slices.DeleteFunc(slices.Clone(s.files), func(f string) bool { return slices.Contains(written, f) })
	if len(left) == 0 {
		return nil
	}
	patch, err := os.CreateTemp("", "lgs-specs-*.diff")
	if err != nil {
		return err
	}
	defer os.Remove(patch.Name())
	if err := patch.Close(); err != nil {
		return err
	}
	if _, err := git(ctx, s.folder, append([]string{"diff", "--cached", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", "--output=" + patch.Name(), s.base, "--"},
		literal(left)...)...); err != nil {
		return err
	}
	_, err = git(ctx, p.Folder, "apply", "--index", "--whitespace=nowarn", patch.Name())
	return err
}
