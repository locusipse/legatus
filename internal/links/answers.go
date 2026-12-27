package links

// The change of the design that follows from an answered question of lgs: a
// model drafts it, forma checks it in a copy, a person accepts it. A decision
// that cites the question is part of it, and is how the design says that the
// answer was followed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/atomicfile"
)

// maxAnswers is how many answers one draft follows; the others are the next
// one's.
const maxAnswers = 5

const answersMessage = "Follow the answers to the questions of a build"

// Answers are the answered questions whose change is not made, with the nodes
// they are about.
type Answers struct {
	Label     string   `json:"label"`
	Project   Project  `json:"project"`
	Questions []Asked  `json:"questions"`
	Nodes     []UsedBy `json:"nodes"`
	Digest    string   `json:"digest"`
}

// Unfollowed are the answered questions about the units, all of the project's
// when units is nil, whose change is not made: the oldest first, as many as one
// draft follows.
func (t Tools) Unfollowed(ctx context.Context, p Project, units []string) ([]Asked, error) {
	all, err := t.Asked(ctx, p)
	out := slices.DeleteFunc(all, func(a Asked) bool {
		return !a.Unfollowed() || units != nil && !slices.ContainsFunc(a.About, func(name string) bool { return slices.Contains(units, name) })
	})
	return out[:min(len(out), maxAnswers)], err
}

// Answers reads what a draft is made from.
func (t Tools) Answers(ctx context.Context, ref string, units []string) (Answers, error) {
	out := Answers{Questions: []Asked{}, Nodes: []UsedBy{}}
	p, err := t.project(ctx, ref)
	if err != nil {
		return out, err
	}
	out.Project, out.Label = p, quoted(p.Name)
	if out.Questions, err = t.Unfollowed(ctx, p, units); err != nil || len(out.Questions) == 0 {
		return out, err
	}
	if err := clean(ctx, p); err != nil {
		return out, err
	}
	var ids []string
	for _, q := range out.Questions {
		ids = append(ids, q.Nodes...)
	}
	if out.Nodes, err = t.usedBy(ctx, p, ids); err != nil {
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

// decisions are the edits that write each answer down as a decision that cites
// its question, the drop that states them, and where.
func (a Answers) decisions(product string) (text string, edits []Edit, said []statement) {
	var lines []string
	for i, q := range a.Questions {
		label, answer := fmt.Sprintf("@answer-%d", i+1), oneLine(q.Answer)
		lines = append(lines, "The answer to "+q.Name+": "+answer)
		words := first(q.Text) + "\n\nDecided: " + answer + "\n"
		edits = append(edits, Edit{Op: "add", Node: label, Text: &words, Manifest: map[string]any{
			"kind": "decision", "name": q.Name + "-answer", "parent": product, "about": q.Nodes,
			"cites": []map[string]string{{"ref": q.ID}}}})
		said = append(said, statement{Node: label, Part: "node", First: i + 1, Last: i + 1, Words: answer})
	}
	return strings.Join(lines, "\n"), edits, said
}

// product is the ID of the product of the graph.
func (d drop) product() (string, error) {
	for _, n := range d.Nodes {
		var m struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal([]byte(n.Manifest), &m) == nil && m.Kind == "product" {
			return n.ID, nil
		}
	}
	return "", errors.New("forma shows no product of the graph")
}

func (a Answers) summary(x AnswerDraft, rows []string) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Change the design of %s to follow what was decided.\n", a.Label)
	for _, q := range a.Questions {
		fmt.Fprintf(&s, "\n%s\n  Decided: %s\n  About: %s\n", first(q.Text), oneLine(q.Answer), strings.Join(q.About, ", "))
	}
	s.WriteString("\nEach answer becomes a decision, which the specs of those units hold.\n")
	if len(rows) == 0 {
		s.WriteString("No other edit is proposed.\n")
	} else {
		fmt.Fprintf(&s, "Edits, drafted by a model and checked by forma:\n%s\n", strings.Join(rows, "\n"))
	}
	fmt.Fprintf(&s, "Why, in the model's words: %s\n", line(x.Why, 2000))
	fmt.Fprintf(&s, "\nWhat will change, in %s only: this change set is accepted and committed, and the specs are written again.\n"+
		"The units it touches are then built again.\n", a.Project.Folder)
	s.WriteString("\nApproving does this. Rejecting changes nothing and builds nothing; a reason asks for another draft.")
	return s.String()
}

// checkAnswers is what code and forma say of a draft before a person sees it.
func (t Tools) checkAnswers(ctx context.Context, x AnswerDraft) (Answers, []Edit, Checked, error) {
	a, err := t.Answers(ctx, x.Project, x.Units)
	if err != nil {
		return a, nil, Checked{}, err
	}
	if len(a.Questions) == 0 || a.Digest != x.Digest {
		return a, nil, Checked{Refused: changed, Stale: true}, nil
	}
	edits, rows, err := editsOf(a.Nodes, x.Edits, "which is no node of a question")
	if err != nil {
		return a, nil, Checked{Refused: err.Error()}, nil
	}
	err = t.copied(ctx, a.Project, func(folder string) error {
		id, _, err := t.follow(ctx, folder, a, x, edits, func(d drop, all []Edit, said []statement) (string, error) {
			return t.propose(ctx, folder, d, "lgs-"+random(), whyAnswers(x), all, said...)
		})
		if err != nil {
			return err
		}
		if _, err := t.forma(ctx, nil, "record", folder, id, "accepted"); err != nil {
			return err
		}
		return t.buildable(ctx, folder, x.Node)
	})
	if err != nil {
		return a, nil, Checked{Refused: "forma refuses it: " + line(err.Error(), 2000)}, nil
	}
	summary := a.summary(x, rows)
	if len(summary) > maxSummary {
		return a, nil, Checked{Refused: "it is too long to show whole: change less"}, nil
	}
	return a, edits, Checked{OK: true, Summary: summary}, nil
}

// follow drops the answers in the graph of folder, and has do take the drop and
// all the edits: the decisions and those of the draft.
func (t Tools) follow(ctx context.Context, folder string, a Answers, x AnswerDraft, edits []Edit,
	do func(drop, []Edit, []statement) (string, error)) (string, drop, error) {
	text, _, _ := a.decisions("")
	d, err := t.drop(ctx, folder, text)
	if err != nil {
		return "", d, err
	}
	product, err := d.product()
	if err != nil {
		return "", d, err
	}
	_, decided, said := a.decisions(product)
	id, err := do(d, append(decided, edits...), said)
	return id, d, err
}

// buildable fails when the design in folder lacks something that a draft can
// mend: an error or a gap. What is open there is not the draft's.
func (t Tools) buildable(ctx context.Context, folder, node string) error {
	if _, err := t.forma(ctx, nil, "spec", folder); err != nil {
		return err
	}
	args := []string{"green", "--json", folder}
	if node != "" {
		args = append(args, node)
	}
	out, err := run(ctx, nil, t.Forma, args...)
	var g struct {
		Missing *struct {
			Errors []string `json:"errors"`
			Gaps   []struct {
				File    string `json:"file"`
				Message string `json:"message"`
			} `json:"gaps"`
		} `json:"missing"`
	}
	if json.Unmarshal(out, &g) != nil || g.Missing == nil {
		return errors.Join(errors.New("unrecognized answer of forma green"), err)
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

// FollowAnswers applies an approved draft and writes the specs again. The same
// draft asked again is answered as applied.
func (t Tools) FollowAnswers(ctx context.Context, x AnswerDraft) (Applied, error) {
	var out Applied
	err := t.exclusive(ctx, func(ctx context.Context) (err error) {
		if out, err = t.followAnswers(ctx, x); err != nil || !out.Applied {
			return err
		}
		_, err = t.writeOwed(ctx, x.Project)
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
	a, edits, v, err := t.checkAnswers(ctx, x)
	switch {
	case err != nil:
		return t.unread(x, err)
	case !v.OK:
		if v.Stale && t.made(ctx, x.Project, x) {
			return Applied{Applied: true}, nil
		}
		return Applied{Why: v.Refused}, nil
	}
	made := done{}
	for _, e := range edits {
		made.Nodes = append(made.Nodes, e.Node)
	}
	if err := t.owe(ctx, a.Project); err != nil {
		return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
	}
	err = t.transact(ctx, a.Project, x, made, func(ctx context.Context, tx *transaction) error {
		_, _, err := t.follow(ctx, a.Project.Folder, a, x, edits, func(d drop, all []Edit, said []statement) (string, error) {
			return "", t.apply(ctx, tx, d, whyAnswers(x), answersMessage, all, said...)
		})
		return err
	})
	if err != nil {
		_ = os.Remove(t.owedFile(a.Project.ID))
		return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
	}
	return Applied{Applied: true}, nil
}

// generated is the folder of the specs in a project's.
const generated = "generated"

func unwritten(ctx context.Context, p Project) (string, error) {
	return git(ctx, p.Folder, "status", "--porcelain", "--untracked-files=all", "--", generated)
}

// Specs that a change makes old are owed from before it until they are written,
// so that they are written though the process dies in between.
type owed struct {
	// Clean says that every spec was committed, so that what differs after is
	// forma's and not the person's.
	Clean bool `json:"clean"`
}

// The folder is below work/, whose files are the records of runs.
func (t Tools) owedFile(project string) string {
	return filepath.Join(t.Home, "work", "specs", digest(project)+".json")
}

func (t Tools) owe(ctx context.Context, p Project) error {
	before, err := unwritten(ctx, p)
	if err != nil {
		return err
	}
	data, err := json.Marshal(owed{Clean: before == ""})
	if err != nil {
		return err
	}
	file := t.owedFile(p.ID)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, data, 0o600)
}

// writeOwed has forma write the specs of a project that are owed, and commits
// them unless the person had changed one. It reports whether any was committed.
func (t Tools) writeOwed(ctx context.Context, id string) (bool, error) {
	file := t.owedFile(id)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var o owed
	if err := json.Unmarshal(data, &o); err != nil {
		return false, fmt.Errorf("unrecognized record of specs to write, %s: %w", file, err)
	}
	p, err := t.project(ctx, id)
	if err != nil {
		return false, err
	}
	if _, err := t.forma(ctx, nil, "spec", p.Folder); err != nil {
		return false, err
	}
	after, err := unwritten(ctx, p)
	if err != nil {
		return false, err
	}
	commits := o.Clean && after != ""
	if commits {
		if _, err := git(ctx, p.Folder, "add", "--all", "--", generated); err != nil {
			return false, err
		}
		if _, err := git(ctx, p.Folder, "commit", "--quiet", "--no-verify", "-m", "Write the specs", "--", generated); err != nil {
			return false, err
		}
	}
	return commits, os.Remove(file)
}
