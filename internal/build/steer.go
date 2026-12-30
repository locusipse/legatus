package build

// Findings about the design: the second look at one before anything becomes of
// it, what a person decided of it before, and what is asked in Forma.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// The limits of the second look at findings.
const (
	// maxChecked is how many findings of one review are looked at again. The
	// others are asked in fixed words.
	maxChecked = 4
	// A look has checkTurns turns, the second only for files it asks for.
	checkTurns = 2
	checkSpecs = 60000 // bytes of specs a look is given
	checkFiles = 60000 // bytes of files a look is given in all
	// checkMostUSD is the most that the looks of one review add to its limit.
	checkMostUSD = 1.0

	maxOptions     = 4
	maxOption      = 300
	maxQuestion    = 600
	maxDrafted     = 8000  // bytes of the edits of a proposed change
	maxDecided     = 40    // decisions a reviewer is told of
	maxDecidedText = 1200  // bytes of each
	maxDecidedAll  = 30000 // bytes of all
)

// How a finding stands that was asked before.
const (
	standsDown    = "turned down"
	standsOpen    = "open" // nothing is decided yet
	standsDecided = "decided"
)

// changeOption is the option of a question that no model worded.
const changeOption = "Change the design so that it says how this is meant."

// A Draft is what is asked about a finding, as a model worded it. It is bounded
// here, and only here.
type Draft struct {
	Question  string            `json:"question"`
	Options   []string          `json:"options,omitempty"`
	Recommend string            `json:"recommend,omitempty"`
	Undo      string            `json:"undo"`
	Edits     []links.DraftEdit `json:"edits,omitempty"` // of one change that settles it
	Why       string            `json:"why,omitempty"`
}

// A second is the answer of a second look at the finding with Index.
type second struct {
	Index     int               `json:"index"`
	Is        string            `json:"is"` // code, gap or conflict
	Unit      string            `json:"unit"`
	Quote     string            `json:"quote"`
	Plan      string            `json:"plan"`
	Question  string            `json:"question"`
	Options   []string          `json:"options"`
	Recommend int               `json:"recommend"` // of the options, from 1; 0 leaves the design
	Undo      string            `json:"undo"`
	Edits     []links.DraftEdit `json:"edits"`
	Why       string            `json:"why"`
}

// draft bounds what a model worded.
func (a second) draft(between bool) *Draft {
	d := &Draft{Question: tool.Line(a.Question, maxQuestion), Undo: a.Undo, Why: tool.Line(a.Why, maxFound)}
	if !slices.Contains([]string{"cheap", "costly", "one-way"}, d.Undo) {
		d.Undo = "costly"
	}
	for i, o := range a.Options {
		o = tool.Line(o, maxOption)
		if o == "" || o == links.LeaveDesign || slices.Contains(d.Options, o) || len(d.Options) == maxOptions {
			continue
		}
		d.Options = append(d.Options, o)
		if a.Recommend == i+1 {
			d.Recommend = o
		}
	}
	if a.Recommend == 0 && len(d.Options) > 0 {
		d.Recommend = links.LeaveDesign
	}
	size := 0
	for _, e := range a.Edits {
		size += len(e.Manifest) + len(e.Text)
	}
	if between && a.Is == "conflict" && size <= maxDrafted {
		d.Edits = a.Edits
	}
	return d
}

// lookedAt is a finding with what a second look at it answered. Only the code
// of one of its units that breaks a line of that unit's spec makes it one about
// code; two units that each meet their spec are a matter of the design.
func (f Finding) lookedAt(a second, specs map[string]string) Finding {
	between := f.Kind == KindBetween
	if between && a.Is == KindCode {
		if _, found := quoted(specs[a.Unit], a.Quote); found && slices.Contains(f.Units, a.Unit) {
			f.Kind, f.Units, f.About = KindCode, []string{a.Unit}, nil
			f.Quote, f.Plan, f.Asked = tool.Line(a.Quote, maxFound), tool.Line(a.Plan, maxFound), ""
			return f
		}
		f.Note = "a second look quoted a line that is in the spec of no unit it names"
	}
	f.Draft = a.draft(between)
	return f
}

// designed reports whether a finding is for the person to decide: it blocks,
// and is not one that is patched.
func designed(f Finding) bool { return f.Blocking && !fixable(f) }

// about are the units that a finding is asked about: those it names, or all of
// its review when it names none that is there.
func (f Finding) about() []string {
	if len(f.Units) > 0 {
		return f.Units
	}
	return f.About
}

// keysOf are the keys of the units as they are now.
func keysOf(units []*Unit, names []string) map[string]string {
	out := map[string]string{}
	for _, u := range units {
		if slices.Contains(names, u.Unit) {
			out[u.Unit] = u.Key
		}
	}
	return out
}

func (t Tools) links() links.Tools { return links.Tools{Forma: t.Forma, Home: t.Home} }

func (a Answer) project() links.Project {
	return links.Project{ID: a.Project.ID, Name: a.Project.Name, Folder: a.Project.Folder}
}

// askedName is the name a finding is asked by. Two may have one title, so it is
// of all their words. When something of that name was decided and does not hold
// any more, it is asked by another.
func (f Finding) askedName(keys map[string]string, asked []links.Asked) string {
	keys = maps.Clone(keys)
	name := links.AskedName(f.Title, f.Detail, keys)
	for _, a := range asked {
		if a.Name == name && !a.Waits() {
			keys[""] = a.ID
			name = links.AskedName(f.Title, f.Detail, keys)
		}
	}
	return name
}

// held are the units that a blocking finding about the design names: they are
// not patched before the person decided, also not for their code. A finding that
// names no unit holds back none.
func held(findings []Finding) map[string]bool {
	out := map[string]bool{}
	for _, f := range findings {
		if designed(f) {
			for _, name := range f.Units {
				out[name] = true
			}
		}
	}
	return out
}

// patchable are the findings that a run may patch while units are held.
func patchable(findings []Finding, held map[string]bool) (out []Finding) {
	for _, f := range findings {
		if fixable(f) && !held[f.Units[0]] {
			out = append(out, f)
		}
	}
	return out
}

// stands says how a finding about the design stands that was asked before: the
// reviewer names what it repeats, or it is the same finding. It counts only for
// the same units, and only while their specs are what they were: when it was
// decided, or, while it is open, when it was asked. A decision about the design
// says nothing of code that breaks it.
func (f Finding) stands(units []*Unit, asked []links.Asked) Finding {
	if !f.Blocking {
		return f // it may be one that was turned down
	}
	f.Standing = ""
	keys := keysOf(units, f.about())
	if !designed(f) || len(keys) == 0 {
		return f
	}
	f.Asked = f.askedName(keys, asked)
	for _, a := range asked {
		if !ofUnits(a, units, keys) || a.Name != f.Repeats && !a.Says(f.Title, f.Detail) {
			continue
		}
		switch {
		case len(a.Changed) > 0:
		case a.TurnedDown():
			f.Blocking, f.Standing, f.Asked, f.Draft = false, standsDown, a.Name, nil
			if f.Said = tool.Line(a.Notes, maxSaid); f.Said == "" {
				f.Said = a.Answer
			}
			return f
		case a.Waits():
			f.Standing, f.Asked = standsOpen, a.Name
		case a.Unfollowed():
			f.Standing, f.Asked = standsDecided, a.Name
		}
	}
	return f
}

// ofUnits reports whether something was asked about the units with these keys,
// and no other.
func ofUnits(a links.Asked, units []*Unit, keys map[string]string) bool {
	left := len(a.Units) + len(a.ByName)
	for _, u := range units {
		if _, ok := keys[u.Unit]; ok != a.Of(u.ID, u.Unit) {
			return false
		}
		if slices.Contains(a.Units, u.ID) {
			left--
		}
		if slices.Contains(a.ByName, u.Unit) {
			left--
		}
	}
	return left == 0 // else it is also about something that is no unit now
}

// A decided is what a reviewer is told of something that was asked before.
type decided struct {
	Name   string   `json:"name"`
	Units  []string `json:"units"`
	Text   string   `json:"text"`
	Status string   `json:"status"`
	Notes  string   `json:"notes,omitempty"`
}

// decisions are what the reviewer is told, the latest first.
func (r *reviewing) decisions() []decided {
	var out []decided
	size := 0
	for _, a := range slices.Backward(r.asked) {
		if !slices.ContainsFunc(r.units, func(u *Unit) bool { return a.Of(u.ID, u.Unit) }) {
			continue
		}
		d := decided{Name: a.Name, Units: a.About, Text: tool.Line(a.Text, maxDecidedText), Status: "waits"}
		switch {
		case a.TurnedDown():
			d.Status, d.Notes = standsDown, tool.Line(a.Notes, maxSaid)
		case !a.Waits() && !a.Unfollowed():
			continue // the design says it now
		}
		if size += len(d.Text) + len(d.Notes) + len(d.Name); len(out) == maxDecided || size > maxDecidedAll {
			break
		}
		out = append(out, d)
	}
	return out
}

// A look is a finding that is looked at again: the task is check for one
// between units, and question for one about the design.
type look struct {
	Index int    `json:"index"`
	Task  string `json:"task"`
	Read  []ref  `json:"read"`
}

// reviewSort says what each finding of the reviewer is, and which of them are
// looked at again.
func (x *step) reviewSort() (any, error) {
	r, refused, err := x.review(x.in.Scope)
	if err != nil || refused != nil {
		return refused, err
	}
	specs := r.specs()
	owed, err := r.a.Owes(x.ctx, x.in.Prior, r.spans, nil, r.asked)
	if err != nil {
		return nil, err
	}
	open := slices.Concat(owed.Stays, owed.Asked, owed.Down)
	findings, looks, more := []Finding{}, []look{}, 0
	for _, f := range x.in.Findings {
		if f = judged(f, specs); len(f.Units) == 0 {
			for _, u := range r.units {
				f.About = append(f.About, u.Unit)
			}
		}
		if now := f.stands(r.a.Units, r.asked); now.Standing != standsDown || !f.quotes(specs) {
			f = now
		} // else the second look says whether it is the code that breaks the line
		findings = append(findings, f)
		if !designed(f) || f.Standing != "" || slices.ContainsFunc(open, func(o Finding) bool { return o.Blocking && f.same(o) }) {
			continue
		}
		if len(looks) == maxChecked {
			more++
			continue
		}
		task := "question"
		if f.Kind == KindBetween {
			task = "check"
		}
		looks = append(looks, look{len(findings) - 1, task, r.shows(f)})
	}
	return map[string]any{"findings": findings, "looks": looks, "looks_left": more, "turns": checkTurns}, nil
}

// quotes reports whether a finding between units quotes a line of one's spec.
func (f Finding) quotes(specs map[string]string) bool {
	return f.Kind == KindBetween && slices.ContainsFunc(f.Units, func(name string) bool {
		_, found := quoted(specs[name], f.Quote)
		return found
	})
}

func (r *reviewing) specs() map[string]string {
	out := map[string]string{}
	for _, u := range r.units {
		out[u.Unit] = u.Spec
	}
	return out
}

// shows are the files a look is given from the start: those that the evidence
// names, then those the units' builds wrote.
func (r *reviewing) shows(f Finding) []ref {
	out := []ref{}
	add := func(repository, name string) {
		if x := (ref{repository, name}); !slices.Contains(out, x) && len(out) < 20 {
			out = append(out, x)
		}
	}
	var units []*Unit
	for _, u := range r.units {
		if slices.Contains(f.Units, u.Unit) {
			units = append(units, u)
		}
	}
	for _, e := range f.Evidence {
		for _, u := range units {
			for _, name := range u.Built.Files {
				if name == e.File {
					add(u.Repository, name)
				}
			}
		}
	}
	for _, u := range units {
		for _, name := range u.Built.Files {
			add(u.Repository, name)
		}
	}
	return out
}

type lookUnit struct {
	Unit       string `json:"unit"`
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Spec       string `json:"spec,omitempty"`
	// Of a finding between units: its node, and what of it a change may write.
	Node     string `json:"node,omitempty"`
	Manifest string `json:"manifest,omitempty"`
	Text     string `json:"text,omitempty"`
}

type lookTask struct {
	Task    string `json:"task"`
	Last    bool   `json:"last"`
	Finding struct {
		Units    []string   `json:"units"`
		Title    string     `json:"title"`
		Detail   string     `json:"detail"`
		Evidence []Evidence `json:"evidence"`
	} `json:"finding"`
	Units   []lookUnit   `json:"units"`
	LeftOut []string     `json:"specs_left_out,omitempty"`
	Files   []string     `json:"files"`
	Opened  []openedFile `json:"opened"`
}

// reviewCheck gives the task of one turn of a second look: the finding, the
// specs of its units and the files that were asked for.
func (x *step) reviewCheck() (any, error) {
	if len(x.in.Findings) != 1 {
		return nil, errors.New("a second look is at one finding")
	}
	r, refused, err := x.review(x.in.Scope)
	if err != nil || refused != nil {
		return refused, err
	}
	f := x.in.Findings[0]
	t := lookTask{Task: "question", Last: x.in.Last, Units: []lookUnit{}, Files: []string{}, Opened: []openedFile{}}
	t.Finding.Units, t.Finding.Title, t.Finding.Detail, t.Finding.Evidence = f.Units, f.Title, f.Detail, f.Evidence
	nodes := map[string]links.UsedBy{}
	if f.Kind == KindBetween {
		t.Task = "check"
		var ids []string
		for _, u := range r.units {
			if slices.Contains(f.Units, u.Unit) {
				ids = append(ids, u.ID)
			}
		}
		// Without them no change is proposed, and it is asked as a question.
		found, err := x.t.links().NodesOf(x.ctx, r.a.project(), ids)
		if err == nil {
			for _, n := range found {
				nodes[n.ID] = n
			}
		}
	}
	room, names, more := checkSpecs, 0, 0
	listed := map[string]bool{}
	for _, u := range r.units {
		if !slices.Contains(f.about(), u.Unit) {
			continue
		}
		out := lookUnit{Unit: u.Unit, Repository: u.Repository, Path: u.Path}
		if len(u.Spec) <= room {
			out.Spec, room = u.Spec, room-len(u.Spec)
		} else {
			t.LeftOut = append(t.LeftOut, u.Unit)
		}
		if n, ok := nodes[u.ID]; ok {
			out.Node, out.Manifest, out.Text = n.ID, n.Manifest, n.Text
		}
		t.Units = append(t.Units, out)
		listed[u.Repository] = true
	}
	for _, s := range r.spans {
		if !listed[s.Repository] {
			continue
		}
		var out reviewedRepository
		if err := r.listing(s, &out, maxListing/4); err != nil {
			return nil, err
		}
		for _, name := range out.Files {
			named(&t.Files, &more, &names, maxListing/2, s.Repository+": "+name)
		}
	}
	room = checkFiles
	for _, f := range x.in.Read {
		o := openedFile{Repository: f.Repository, Path: f.Path, Missing: "it is no repository of this review"}
		if i := slices.IndexFunc(r.spans, func(s Span) bool { return s.Repository == f.Repository }); i >= 0 {
			if o.Content, o.Missing, err = r.file(r.spans[i], f.Path, room); err != nil {
				return nil, err
			}
			room -= len(o.Content)
		}
		t.Opened = append(t.Opened, o)
	}
	task, err := encoded(t)
	if err != nil {
		return nil, err
	}
	return map[string]any{"task": strings.TrimSpace(task)}, nil
}

// lookEstimate is the typical cost of a second look: one turn with the specs
// and the files of two of the units.
func lookEstimate(diff, specs, units int) float64 {
	n := max(1, units)
	return price.Turn(min(2*specs/n, specs, checkSpecs) + min(2*diff/n, diff, checkFiles))
}

// foundAt words the commit of each repository that a finding is of.
func (r *reviewing) foundAt(f Finding) string {
	var out []string
	for _, s := range r.spans {
		if slices.ContainsFunc(r.units, func(u *Unit) bool { return u.Repository == s.Repository && slices.Contains(f.about(), u.Unit) }) {
			out = append(out, s.Repository+" "+s.Tip[:12])
		}
	}
	return strings.Join(out, ", ")
}

// asking is what is asked in Forma of a finding: the model's words where there
// are some, and always the option that leaves the design as it is.
func (f Finding) asking(name, project string, names, ids []string) links.Asking {
	d := Draft{Undo: "costly"}
	if f.Draft != nil {
		d = *f.Draft
	}
	if d.Question == "" {
		d.Question = "What is meant here: " + f.Title + "?"
	}
	if len(d.Options) == 0 {
		d.Options, d.Recommend = []string{changeOption}, changeOption
	}
	options := append(slices.Clone(d.Options), links.LeaveDesign)
	if !slices.Contains(options, d.Recommend) {
		d.Recommend = options[0]
	}
	lines := append([]string{d.Question, ""}, links.Found(project, f.Title, names, ids)...)
	lines = append(lines, "Found at: "+f.At)
	if f.Detail != "" {
		lines = append(lines, "Detail: "+f.Detail)
	}
	for _, e := range f.Evidence {
		lines = append(lines, "In "+e.File+": "+e.What)
	}
	if d.Why != "" {
		lines = append(lines, "", "Why this is asked: "+d.Why)
	}
	return links.Asking{Name: name, Text: strings.Join(lines, "\n") + "\n", About: ids,
		Options: options, Recommend: d.Recommend, Undo: d.Undo, Edits: d.Edits}
}

// A Waiting is what a person decides in Forma before a build goes on.
type Waiting struct {
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	Units []string `json:"units"`
	Says  string   `json:"says"`
	How   []string `json:"how"` // the commands that decide it
}

// steer asks in Forma what the findings of the run leave to the person, each
// once, and says what waits: that, and what the review says waited before.
func (x *step) steer() (any, error) {
	keys := func(f Finding) map[string]string { return keysOf(x.all, f.about()) }
	var all []links.Asking
	names := map[string]bool{}
	for _, name := range x.in.Waits {
		names[name] = true
	}
	for _, f := range x.in.Findings {
		of := keys(f)
		if !designed(f) || f.Asked == "" || len(of) == 0 {
			continue
		}
		names[f.Asked] = true
		if f.Standing != "" {
			continue
		}
		var units, ids []string
		for _, u := range x.all {
			if _, ok := of[u.Unit]; ok {
				units, ids = append(units, u.Unit), append(ids, u.ID)
			}
		}
		all = append(all, f.asking(f.Asked, x.u.Project.Name, units, ids))
	}
	why := ""
	var left []string
	if len(all) > 0 {
		var err error
		if left, err = x.t.links().Ask(x.ctx, x.u.project(), all); err != nil {
			why = tool.Line(err.Error(), 2*maxText)
		}
	}
	there, err := x.t.links().Asked(x.ctx, x.u.project())
	if err != nil {
		return nil, err
	}
	waiting, decided := []Waiting{}, []string{}
	for _, a := range there {
		switch {
		case !names[a.Name]:
		case a.Waits():
			w := waits(a, x.u.Project.Folder)
			if slices.Contains(left, a.Name) {
				w.How = append([]string{leftUncommitted(x.u.Project.Folder)}, w.How...)
			}
			waiting = append(waiting, w)
		default: // since the review, or before it with its change not made
			decided = append(decided, a.Name)
		}
	}
	return map[string]any{"waiting": waiting, "decided": decided, "why": why, "folder": x.u.Project.Folder}, nil
}

// leftUncommitted is said of what an earlier try wrote and did not commit, and
// that is asked in other words now.
func leftUncommitted(folder string) string {
	return "it is not committed: an earlier try was cut short and this review words it otherwise, so it is left as it is; " +
		"commit it in " + folder + " once you have answered"
}

// waits words how to decide what is not decided.
func waits(a links.Asked, folder string) Waiting {
	says, _, _ := strings.Cut(strings.TrimSpace(a.Text), "\n")
	at := shellWord(folder)
	w := Waiting{Name: a.Name, Kind: a.Kind, Units: a.About, Says: tool.Line(says, maxQuestion),
		How: []string{"lgs forma record --answer '<option>' " + at + " " + a.Name + " answered"}}
	if a.Undecided() {
		w.How = append([]string{"it was answered without an option, which decides nothing, and Forma answers no question twice"},
			a.ByHand(folder, "<option>")...)
	}
	if a.Kind == links.Proposed {
		w.How = []string{"lgs forma record " + at + " " + a.Name + " accepted", "lgs forma record --notes '<why>' " + at + " " + a.Name + " rejected"}
	}
	return w
}

// shellWord is a path as a word of a command to copy.
func shellWord(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return !wordRune(r) && !strings.ContainsRune("/._-", r) }) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// answers gives what a draft of the change that follows from answered questions
// is made from.
func (x *step) answers() (any, error) {
	units, refused, err := x.selected()
	if err != nil || refused != nil {
		return refused, err
	}
	a, err := x.t.links().Answers(x.ctx, x.in.Project, units)
	if err != nil {
		return stepRefusal{"answers", tool.Line(err.Error(), 2*maxText)}, nil
	}
	if len(a.Questions) == 0 {
		return map[string]any{"questions": 0}, nil
	}
	// Before a draft is paid for.
	if err := x.t.links().Blocked(x.ctx, a); err != nil {
		return stepRefusal{"answers", tool.Line(err.Error(), 2*maxText)}, nil
	}
	type answered struct {
		Name     string   `json:"name"`
		Question string   `json:"question"`
		Answer   string   `json:"answer"`
		Units    []string `json:"units"`
	}
	var questions []answered
	for _, q := range a.Questions {
		questions = append(questions, answered{q.Name, tool.Line(q.Text, maxFound+maxQuestion), tool.Line(q.Answer, maxOption), q.About})
	}
	task := map[string]any{"questions": questions, "nodes": a.Nodes}
	if len(a.LeftOut) > 0 {
		task["nodes_left_out"] = a.LeftOut
	}
	return map[string]any{"questions": len(questions), "digest": a.Digest, "label": a.Label, "task": task,
		"by_hand": byHand(a.Questions, a.Project.Folder)}, nil
}

// byHand says how a person settles answers that no draft follows, or that they
// regret.
func byHand(questions []links.Asked, folder string) string {
	out := []string{"To settle it by hand instead:"}
	for _, q := range questions {
		out = append(out, "  "+q.Name+": to turn the finding down after all, "+strings.Join(q.ByHand(folder, links.LeaveDesign), "; or "))
	}
	return strings.Join(out, "\n")
}

// Undecided says of each question that was answered without an option how to
// decide it.
func Undecided(asked []links.Asked, folder string) (out []string) {
	for _, a := range asked {
		if a.Undecided() {
			out = append(out, a.Name+" was answered without an option, which decides nothing, and Forma answers no question twice: "+
				strings.Join(a.ByHand(folder, "<option>"), "; or "))
		}
	}
	return out
}

// selected are the units of the node of the step, nil for all of the project.
func (x *step) selected() ([]string, *stepRefusal, error) {
	if x.in.Node == "" {
		return nil, nil, nil
	}
	if refused, err := x.load(x.in.Node, ""); err != nil || refused != nil {
		return nil, refused, err
	}
	return append([]string{}, x.u.Selected...), nil, nil
}

// draft checks a drafted change, or applies the one the person accepted.
func (x *step) draft(apply bool) (any, error) {
	if apply {
		// A repeated step finds what the first left, or waits for it: a design
		// that is half changed cannot be read.
		if _, err := x.t.links().Recover(x.ctx, x.in.Project); err != nil {
			return links.Applied{Why: tool.Line(err.Error(), maxText)}, nil
		}
	}
	units, refused, err := x.selected()
	if err != nil || refused != nil {
		return refused, err
	}
	d := links.AnswerDraft{Draft: x.in.Draft, Units: units, Node: x.in.Node}
	d.Project = x.in.Project
	if apply {
		return x.t.links().FollowAnswers(x.ctx, d)
	}
	return x.t.links().CheckAnswers(x.ctx, d)
}

// HalfMade fails, in forma's words, when a change of the design is half made
// and forma does not put it back.
func (t Tools) HalfMade(ctx context.Context, p links.Project) error {
	return t.links().HalfMade(ctx, p)
}

// Head is the last commit of a project's folder.
func (t Tools) Head(ctx context.Context, p links.Project) (string, error) {
	return t.links().Head(ctx, p)
}

// MadeSince waits for what is being written into a design and gives the commits
// of p since from that follow answers, as links.Tools.MadeSince does.
func (t Tools) MadeSince(ctx context.Context, p links.Project, from string, limit time.Duration, waiting func()) ([]string, bool, error) {
	return t.links().MadeSince(ctx, p, from, limit, waiting)
}

// Recover puts back what a change to the design left half made when it was cut
// short, and writes the specs it owes. It returns what to tell the person.
func (t Tools) Recover(ctx context.Context, project string) (string, error) {
	return t.links().Recover(ctx, project)
}

// RecoverAll is Recover for every project.
func (t Tools) RecoverAll(ctx context.Context) ([]string, error) { return t.links().RecoverAll(ctx) }

// Asked is what lgs asked of the project of the answer.
func (t Tools) Asked(ctx context.Context, a Answer) ([]links.Asked, error) {
	return t.links().Decided(ctx, a.project())
}

// Unfollowed is how many answered questions about the units selected wait for
// their change.
func (a Answer) Unfollowed(node string, asked []links.Asked) int {
	units := a.Selected
	if node == "" {
		units = nil
	}
	return len(links.Unfollowed(asked, units))
}

// Elsewhere says of the answered questions that wait for their change and are
// about none of the units selected which build makes it. A plain build has none.
func (a Answer) Elsewhere(asked []links.Asked) string {
	here := links.Unfollowed(asked, a.Selected)
	var names []string
	for _, q := range links.Unfollowed(asked, nil) {
		if !slices.ContainsFunc(here, func(h links.Asked) bool { return h.ID == q.ID }) {
			names = append(names, q.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "run lgs build without a node to draft the change of the design that follows from " + strings.Join(capped(names), ", ")
}

// The limits of drafting the change that follows from answers, as
// workflows/build has them.
const (
	draftTurns   = 3
	draftTurnUSD = 0.5
)

// DraftCost says what drafting costs, before anything is spent.
func DraftCost(n int, maxUSD float64) string {
	return fmt.Sprintf("first a model drafts the change of the design that follows from %s: typically %.2f USD a draft, at most %d drafts of %.2f, within that limit. "+
		"You accept the change before it is made, and the build after", count(n, "answered question"), price.Turn(20000), draftTurns, min(draftTurnUSD, maxUSD))
}
