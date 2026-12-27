package build

// The review of a finished build: what the reviewer is given of the build's
// branches, what it may open, and what its findings count as. Every read is of
// git's objects at the commits the review was started on, never of a working
// tree, and nothing here writes a repository, runs a command of the project or
// makes a commit.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// ReviewWorkflow reviews what a build committed, in one child run of it.
const ReviewWorkflow = "legatus/review"

// The limits of a review. The sizes keep the task of a turn under what a step
// may answer, and a turn's estimated price under a third of a dollar.
const (
	reviewTurns  = 4      // of the reviewer, a turn that was lost included
	reviewDiff   = 100000 // bytes of the difference that a turn is given
	reviewSpecs  = 100000 // bytes of the units' specs that a turn is given
	reviewOpened = 100000 // bytes a review may open in all, over its turns
	// reviewMostUSD is the most one review can cost: its run is given no more.
	// Four turns at their full size are estimated at 1.30.
	reviewMostUSD = 2.0
	// reviewHoldUSD is held back from the units' budgets for one review: a
	// turn's whole limit, which is about three turns at their full size.
	reviewHoldUSD = 1.0

	maxFindings  = 40
	maxTitle     = 200
	maxFound     = 1500
	maxEvidence  = 6
	maxEvidenced = 300
	maxEvalSaid  = 500
	// A shorter quote is in any spec by chance, and does not count.
	minQuote = 12
)

// A Span is what is reviewed of one repository: from where the build's branch
// left what was checked out, to its tip.
type Span struct {
	Repository string `json:"repository"`
	From       string `json:"from"`
	Tip        string `json:"tip"`
}

// Tips is the tip of each repository a review reads.
func Tips(spans []Span) map[string]string {
	out := map[string]string{}
	for _, s := range spans {
		out[s.Repository] = s.Tip
	}
	return out
}

// spans are the repositories with work of a build that what is checked out does
// not hold, with the tip that tip gives for each.
func spans(ctx context.Context, repositories []Repository, units []*Unit, tip func(Repository) (string, error)) ([]Span, error) {
	out := []Span{}
	for _, r := range repositories {
		if r.Path == "" || r.Problem != "" || r.Head == "" ||
			!slices.ContainsFunc(units, func(u *Unit) bool { return u.Repository == r.Name }) {
			continue
		}
		at, err := tip(r)
		if err != nil {
			return nil, err
		}
		if at == "" {
			continue
		}
		from, err := tool.GitRead(ctx, r.Path, nil, "--no-replace-objects", "merge-base", r.Head, at)
		if err != nil {
			return nil, fmt.Errorf("read %s: git merge-base: %w", tool.Quoted(r.Path), err)
		}
		if f := strings.TrimSpace(string(from)); f != at {
			out = append(out, Span{r.Name, f, at})
		}
	}
	return out, nil
}

// Unmerged is what a review would read of a design that has nothing to build:
// empty when what is checked out holds all that was built.
func (a Answer) Unmerged(ctx context.Context) ([]Span, error) {
	return spans(ctx, a.Repositories, a.Units, func(r Repository) (string, error) { return r.Base, nil })
}

// onBranch are the units a build committed in a span.
func onBranch(ctx context.Context, repositories []Repository, units []*Unit, spans []Span) ([]*Unit, error) {
	out := []*Unit{}
	for _, u := range units {
		i := slices.IndexFunc(spans, func(s Span) bool { return s.Repository == u.Repository })
		if i < 0 || u.Built.Commit == "" {
			continue
		}
		at := slices.IndexFunc(repositories, func(r Repository) bool { return r.Name == u.Repository })
		// Exit 1 is that the commit is not in what was there before the branch.
		if _, err := tool.GitRead(ctx, repositories[at].Path, nil, "merge-base", "--is-ancestor", u.Built.Commit, spans[i].From); err != nil {
			out = append(out, u)
		}
	}
	return out, nil
}

// A ref is what a reviewer asks to open: a file of a repository at its tip, or
// with no repository the spec of the unit the path names.
type ref struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
}

// A reviewing is a review at work: the design at the review's commits.
type reviewing struct {
	ctx   context.Context
	a     Answer
	spans []Span
	units []*Unit // committed on the branches, in the order of the plan
}

func (r *reviewing) dir(name string) string {
	for _, repo := range r.a.Repositories {
		if repo.Name == name {
			return repo.Path
		}
	}
	return ""
}

func (r *reviewing) git(repository string, args ...string) ([]byte, error) {
	out, err := tool.GitRead(r.ctx, r.dir(repository), nil, append([]string{"--no-replace-objects", "--literal-pathspecs"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("read %s: git %s: %w", tool.Quoted(r.dir(repository)), args[0], err)
	}
	return out, nil
}

// entry is what a commit holds at a path: its mode and object, "" for nothing.
func (r *reviewing) entry(s Span, name string) (mode, object string, err error) {
	out, err := r.git(s.Repository, "ls-tree", "-z", "--full-tree", s.Tip, "--", name)
	if err != nil {
		return "", "", err
	}
	head, found, ok := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\t")
	fields := strings.Fields(head)
	if !ok || found != name || len(fields) != 3 {
		return "", "", nil
	}
	return fields[0], fields[2], nil
}

func (r *reviewing) size(repository, object string) (int, error) {
	out, err := r.git(repository, "cat-file", "-s", object)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

const noRoom = "no room for it: the review has opened all it may"

// file reads one file at the tip of a span, with room bytes left to open. The
// answer says why when it is not given.
func (r *reviewing) file(s Span, name string, room int) (content, missing string, err error) {
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || path.Clean(name) != name || name == "." ||
		slices.Contains(strings.Split(name, "/"), "..") || strings.ContainsFunc(name, unicode.IsControl) {
		return "", "it is not a plain path inside the repository", nil
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		mode, object, err := r.entry(s, at)
		if err != nil {
			return "", "", err
		}
		last := i == len(parts)-1
		switch {
		case mode == "":
			return "", "it is not in the commit that is reviewed", nil
		case mode == "120000":
			target, err := r.git(s.Repository, "cat-file", "blob", object)
			if err != nil {
				return "", "", err
			}
			to := path.Join(path.Dir(at), string(target))
			if path.IsAbs(string(target)) || to == ".." || strings.HasPrefix(to, "../") {
				return "", "it is, or goes through, a link that leads outside the repository", nil
			}
			return "", "it is, or goes through, a link: open " + tool.Quoted(path.Join(to, strings.Join(parts[i+1:], "/"))) + " instead", nil
		case mode == "160000":
			return "", "it is another repository", nil
		case mode == "040000" && last:
			return "", "it is a folder", nil
		case mode != "040000" && !last:
			return "", "it is not in the commit that is reviewed", nil
		case last:
			n, err := r.size(s.Repository, object)
			switch {
			case err != nil:
				return "", "", err
			case n > maxFile:
				return "", "it is too large to be given", nil
			case n > room:
				return "", noRoom, nil
			}
			b, err := r.git(s.Repository, "cat-file", "blob", object)
			if err != nil {
				return "", "", err
			}
			if !text(b) {
				return "", "it is not text", nil
			}
			return string(b), "", nil
		}
	}
	return "", "it is not in the commit that is reviewed", nil
}

func text(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

type reviewedRepository struct {
	Name     string   `json:"name"`
	Changed  []string `json:"changed"`
	More     int      `json:"changed_not_named,omitempty"`
	Files    []string `json:"files"`
	FilesOut int      `json:"files_left_out"`
	Diff     string   `json:"diff"`
	LeftOut  []string `json:"diff_left_out"`
	LeftMore int      `json:"diff_left_out_not_named,omitempty"`
}

type reviewedEval struct {
	ID     string `json:"id"`
	Text   string `json:"text,omitempty"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type reviewedUnit struct {
	Unit       string         `json:"unit"`
	Repository string         `json:"repository"`
	Path       string         `json:"path"`
	State      string         `json:"state"`
	Spec       string         `json:"spec,omitempty"`
	Evals      []reviewedEval `json:"evals"`
}

type openedFile struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Content    string `json:"content,omitempty"`
	Missing    string `json:"missing,omitempty"`
}

type reviewTask struct {
	Task string `json:"task"`
	// Last says that this turn is the last: asking for more ends the review.
	Last         bool                 `json:"last"`
	Repositories []reviewedRepository `json:"repositories"`
	Units        []reviewedUnit       `json:"units"`
	SpecsLeftOut []string             `json:"specs_left_out"`
	Opened       []openedFile         `json:"opened"`
}

// named adds name to a list while it has room for it.
func named(list *[]string, more *int, size *int, name string) {
	if *size += len(name) + 3; *size > maxListing {
		*more++
		return
	}
	*list = append(*list, name)
}

// difference fills in what changed in a span, with room bytes of the
// difference left, and gives every file that is left out.
func (r *reviewing) difference(s Span, out *reviewedRepository, room *int) (left []string, err error) {
	raw, err := r.git(s.Repository, "diff-tree", "-r", "-z", "--no-renames", s.From, s.Tip)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(string(raw), "\x00")
	var diff strings.Builder
	names, leftNames := 0, 0
	for i := 0; i+1 < len(parts); i += 2 {
		fields, name := strings.Fields(parts[i]), parts[i+1]
		if len(fields) != 5 {
			continue
		}
		named(&out.Changed, &out.More, &names, name)
		fits := *room > 0
		// A file far over the room is not read to find that out.
		for j, object := range fields[2:4] {
			mode := strings.TrimPrefix(fields[j], ":")
			if !fits || strings.Trim(object, "0") == "" || mode == "160000" {
				continue
			}
			n, err := r.size(s.Repository, object)
			if err != nil {
				return nil, err
			}
			fits = n <= 2*reviewDiff
		}
		if fits {
			patch, err := r.git(s.Repository, "diff-tree", "-r", "-p", "--text", "--no-renames", "--no-color",
				"--no-ext-diff", "--no-textconv", s.From, s.Tip, "--", name)
			if err != nil {
				return nil, err
			}
			if fits = len(patch) <= *room && text(patch); fits {
				diff.Write(patch)
				*room -= len(patch)
			}
		}
		if !fits {
			left = append(left, name)
			named(&out.LeftOut, &out.LeftMore, &leftNames, name)
		}
	}
	out.Diff = diff.String()
	return left, nil
}

// listing names the files at the tip of a span.
func (r *reviewing) listing(s Span, out *reviewedRepository) error {
	raw, err := r.git(s.Repository, "ls-tree", "-r", "-z", "--name-only", "--full-tree", s.Tip)
	if err != nil {
		return err
	}
	size := 0
	for _, name := range strings.Split(string(raw), "\x00") {
		if name != "" {
			named(&out.Files, &out.FilesOut, &size, name)
		}
	}
	return nil
}

// results is what was found of each eval: what forma was last given, and else
// what the commit of the unit says.
func (r *reviewing) results(u *Unit) []reviewedEval {
	found := map[string]Result{}
	for _, x := range u.Built.Results {
		found[x.ID] = x
	}
	if r.a.Results != nil && r.a.Results.Graph == r.a.Graph {
		for _, x := range r.a.Results.Results {
			found[x.ID] = x
		}
	}
	out := []reviewedEval{}
	for _, e := range u.Evals {
		x, ok := found[e.ID]
		if !ok {
			x.Status = "none"
		}
		out = append(out, reviewedEval{e.ID, cut(e.Text, maxEvalSaid), x.Status, cut(x.Detail, maxEvalSaid)})
	}
	return out
}

// cut is at most n bytes of s, with no half of a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + " ..."
}

// view is the task of a turn that has asked for read, and what of the review's
// subject the reviewer has not been shown.
func (r *reviewing) view(read []ref) (reviewTask, []string, error) {
	t := reviewTask{Task: "review", Repositories: []reviewedRepository{}, Units: []reviewedUnit{},
		SpecsLeftOut: []string{}, Opened: []openedFile{}}
	notShown := []string{}
	room := reviewDiff
	var left []ref
	for _, s := range r.spans {
		out := reviewedRepository{Name: s.Repository, Changed: []string{}, Files: []string{}, LeftOut: []string{}}
		if err := r.listing(s, &out); err != nil {
			return t, nil, err
		}
		names, err := r.difference(s, &out, &room)
		if err != nil {
			return t, nil, err
		}
		for _, name := range names {
			left = append(left, ref{s.Repository, name})
		}
		t.Repositories = append(t.Repositories, out)
	}
	room = reviewSpecs
	for _, u := range r.units {
		out := reviewedUnit{Unit: u.Unit, Repository: u.Repository, Path: u.Path, State: u.Built.State, Evals: r.results(u)}
		if len(u.Spec) <= room {
			out.Spec, room = u.Spec, room-len(u.Spec)
		} else {
			t.SpecsLeftOut = append(t.SpecsLeftOut, u.Unit)
			left = append(left, ref{"", u.Unit})
		}
		t.Units = append(t.Units, out)
	}
	shown, seen := map[ref]bool{}, map[ref]bool{}
	room = reviewOpened
	for _, f := range read {
		if seen[f] {
			continue
		}
		seen[f] = true
		o := openedFile{Repository: f.Repository, Path: f.Path}
		switch i := slices.IndexFunc(r.spans, func(s Span) bool { return s.Repository == f.Repository }); {
		case f.Repository == "":
			u := slices.IndexFunc(r.units, func(u *Unit) bool { return u.Unit == f.Path })
			switch {
			case u < 0:
				o.Missing = "it is no unit of this review"
			case len(r.units[u].Spec) > room:
				o.Missing = noRoom
			default:
				o.Content = r.units[u].Spec
			}
		case i < 0:
			o.Missing = "it is no repository of this review"
		default:
			var err error
			if o.Content, o.Missing, err = r.file(r.spans[i], f.Path, room); err != nil {
				return t, nil, err
			}
		}
		if o.Missing == "" {
			shown[f], room = true, room-len(o.Content)
		} else if o.Missing == noRoom && !slices.Contains(left, f) {
			left = append(left, f)
		}
		t.Opened = append(t.Opened, o)
	}
	for _, f := range left {
		switch {
		case shown[f]:
		case f.Repository == "":
			notShown = append(notShown, "the spec of "+f.Path)
		default:
			notShown = append(notShown, f.Repository+": "+f.Path)
		}
	}
	return t, notShown, nil
}

// The kinds of a finding.
const (
	KindCode    = "code"    // the code of one unit breaks a line of its spec
	KindDesign  = "design"  // about the design
	KindBetween = "between" // between units, and undecided
)

// Evidence is what shows a finding.
type Evidence struct {
	File string `json:"file"`
	What string `json:"what"`
}

// A Finding is one finding of a reviewer. Kind and Note are decided here, not
// by the reviewer.
type Finding struct {
	Units    []string   `json:"units"`
	Blocking bool       `json:"blocking"`
	Title    string     `json:"title"`
	Detail   string     `json:"detail"`
	Evidence []Evidence `json:"evidence"`
	Quote    string     `json:"quote"`
	Kind     string     `json:"kind,omitempty"`
	Note     string     `json:"note,omitempty"`
}

// spaced is a text with every run of white space as one space.
func spaced(s string) string { return strings.Join(strings.Fields(s), " ") }

// judged says what a finding is, by the specs of the units of the review.
func judged(f Finding, specs map[string]string) Finding {
	line := func(s string, n int) string { return tool.Line(s, n) }
	units, unknown := []string{}, []string{}
	for _, name := range f.Units {
		switch _, ok := specs[name]; {
		case slices.Contains(units, name):
		case ok:
			units = append(units, name)
		default:
			unknown = append(unknown, line(name, tool.MaxName))
		}
	}
	out := Finding{Units: units, Blocking: f.Blocking, Title: line(f.Title, maxTitle), Detail: line(f.Detail, maxFound),
		Evidence: []Evidence{}, Quote: line(f.Quote, maxFound), Kind: KindDesign}
	for i, e := range f.Evidence {
		if i < maxEvidence {
			out.Evidence = append(out.Evidence, Evidence{line(e.File, maxEvidenced), line(e.What, maxEvidenced)})
		}
	}
	quote := spaced(f.Quote)
	switch {
	case len(unknown) > 0:
		out.Note = "it names " + strings.Join(unknown, ", ") + ", which this review holds no unit of"
	case len(units) > 1:
		out.Kind = KindBetween
	case len(units) == 1 && utf8.RuneCountInString(quote) >= minQuote:
		if strings.Contains(spaced(specs[units[0]]), quote) {
			out.Kind = KindCode
		} else {
			out.Note = "the quoted line is not in the spec of " + units[0]
		}
	}
	return out
}

// reviewLines words a review: the blocking findings first, then the others, and
// what it was not shown.
func reviewLines(findings []Finding, notShown []string) []string {
	blocking := 0
	for _, f := range findings {
		if f.Blocking {
			blocking++
		}
	}
	lines := []string{"Review: no blocking finding."}
	if blocking > 0 {
		lines = []string{fmt.Sprintf("Review: the branch is not ready to merge: %s.", count(blocking, "blocking finding"))}
	}
	for i, f := range findings {
		if i == 0 && f.Blocking {
			lines = append(lines, "Blocking:")
		}
		if i == blocking {
			lines = append(lines, "Other findings:")
		}
		of := strings.Join(f.Units, ", ")
		var what string
		switch f.Kind {
		case KindCode:
			what = "the code of " + of + " breaks its spec"
		case KindBetween:
			what = "between units: " + of
		default:
			what = "about the design"
			if of != "" {
				what += ": " + of
			}
		}
		lines = append(lines, fmt.Sprintf("- %s (%s)", f.Title, what))
		if f.Detail != "" {
			lines = append(lines, "  "+f.Detail)
		}
		if f.Kind == KindCode {
			lines = append(lines, "  The spec says: "+f.Quote)
		}
		for _, e := range f.Evidence {
			lines = append(lines, "  In "+e.File+": "+e.What)
		}
		if f.Note != "" {
			lines = append(lines, "  Note: "+f.Note+".")
		}
	}
	if len(notShown) > 0 {
		said, more := []string{}, 0
		size := 0
		for _, name := range notShown {
			named(&said, &more, &size, tool.Line(name, maxEvidenced))
		}
		if more > 0 {
			said = append(said, fmt.Sprintf("and %d more", more))
		}
		lines = append(lines, "The review was not shown: "+strings.Join(said, ", "))
	}
	return lines
}

// review loads the design at the commits of the spans.
func (x *step) review(spans []Span) (*reviewing, *stepRefusal, error) {
	at := map[string]string{}
	for _, s := range spans {
		if !objectName.MatchString(s.From) || !objectName.MatchString(s.Tip) {
			return nil, nil, errors.New("a review's commits are full object names")
		}
		at[s.Repository] = s.Tip
	}
	ask := func(specs ...string) (Answer, *stepRefusal, error) {
		a, err := x.t.Units(x.ctx, x.in.Project, "", at, specs...)
		switch {
		case err != nil:
			return a, nil, err
		case a.Refused != "":
			return a, &stepRefusal{a.Refused, a.Why}, nil
		case a.Graph != x.in.Graph:
			return a, nil, errChanged
		}
		return a, nil, nil
	}
	a, refused, err := ask()
	if err != nil || refused != nil {
		return nil, refused, err
	}
	units, err := onBranch(x.ctx, a.Repositories, a.Units, spans)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
	}
	if len(names) > 0 {
		if a, refused, err = ask(names...); err != nil || refused != nil {
			return nil, refused, err
		}
		for i, u := range units {
			units[i] = a.Units[slices.IndexFunc(a.Units, func(w *Unit) bool { return w.Unit == u.Unit })]
		}
	}
	return &reviewing{ctx: x.ctx, a: a, spans: spans, units: units}, nil, nil
}

// reviewScope says what a review reads: the branch of the build, or where there
// is none, what a build would start from.
func (x *step) reviewScope() (any, error) {
	refused, err := x.load("", "")
	switch {
	case err != nil:
		return nil, err
	case refused != nil:
		return refused, nil
	case x.in.Graph != x.u.Graph:
		return nil, errChanged
	}
	found, err := spans(x.ctx, x.u.Repositories, x.all, func(r Repository) (string, error) { return x.tip(r.Name) })
	if err != nil {
		return nil, err
	}
	return map[string]any{"scope": found, "tips": Tips(found), "turns": reviewTurns}, nil
}

// reviewLook gives the task of one turn of the reviewer.
func (x *step) reviewLook() (any, error) {
	r, refused, err := x.review(x.in.Scope)
	if err != nil || refused != nil {
		return refused, err
	}
	task, _, err := r.view(x.in.Read)
	if err != nil {
		return nil, err
	}
	task.Last = x.in.Last
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(task); err != nil {
		return nil, err
	}
	return map[string]any{"task": strings.TrimSpace(b.String())}, nil
}

// reviewSettle decides what the reviewer's findings are.
func (x *step) reviewSettle() (any, error) {
	r, refused, err := x.review(x.in.Scope)
	if err != nil || refused != nil {
		return refused, err
	}
	_, notShown, err := r.view(x.in.Read)
	if err != nil {
		return nil, err
	}
	specs := map[string]string{}
	for _, u := range r.units {
		specs[u.Unit] = u.Spec
	}
	findings := []Finding{}
	for _, f := range x.in.Findings {
		findings = append(findings, judged(f, specs))
	}
	slices.SortStableFunc(findings, func(a, b Finding) int {
		switch {
		case a.Blocking == b.Blocking:
			return 0
		case a.Blocking:
			return -1
		}
		return 1
	})
	over := max(0, len(findings)-maxFindings)
	findings = findings[:len(findings)-over]
	lines := reviewLines(findings, notShown)
	if over > 0 {
		lines = append(lines, fmt.Sprintf("%d more findings are not listed.", over))
	}
	ready := !slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking })
	return map[string]any{"findings": findings, "not_shown": notShown, "lines": lines, "ready": ready}, nil
}

// planReview is what a plan says of its review.
type planReview struct {
	Hold float64 `json:"hold_usd"` // held back from the units
	Most float64 `json:"most_usd"` // the most the review may cost
}

// reviewEstimate is the typical cost of a review: its difference and specs,
// read once.
func reviewEstimate(diff, specs int) float64 {
	return math.Ceil(price.Turn(min(diff, reviewDiff)+min(specs, reviewSpecs))*100) / 100
}
