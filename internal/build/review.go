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

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// ReviewWorkflow reviews what a build committed, in one child run of it.
const ReviewWorkflow = "legatus/review"

// The limits of a review. The sizes keep a turn's estimated price under half a
// dollar; a step's answer is measured and cut to reviewOutput.
const (
	reviewTurns  = 4      // of the reviewer, a turn that was lost included
	reviewDiff   = 100000 // bytes of the difference that a turn is given
	reviewSpecs  = 100000 // bytes of the units' specs that a turn is given
	reviewOpened = 100000 // bytes a review may open in all, over its turns
	reviewEvals  = 100000 // bytes of the units' evals that a turn is given
	// reviewOutput is the most a step of the review answers: under the
	// max_output_bytes of its bundle.
	reviewOutput = 1000000
	// A link with a longer target leads to no path.
	maxLinkTarget = 4096
	// reviewMostUSD is the most one review can cost: its run is given no more.
	// Four turns at their full size are estimated at 1.60.
	// The second looks at its findings have checkMostUSD of it: four, of one
	// turn at its full size each, are estimated at 0.72.
	reviewMostUSD = 2.0 + checkMostUSD
	// reviewHoldUSD is held back from the units' budgets for one review. It pays
	// for one turn of the reviewer at its full size, estimated at 0.40, and for
	// three second looks at theirs, 0.18 each.
	reviewHoldUSD = 1.0

	maxFindings  = 40
	maxTitle     = 200
	maxFound     = 1500
	maxEvidence  = 6
	maxEvidenced = 300
	maxEvalSaid  = 500
	// A quote with fewer letters and digits is in any spec by chance, and does
	// not count.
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
// not hold, with the tip that tip gives for each: those of the design's units,
// and those on a build's branch that the design has no unit of any more.
func spans(ctx context.Context, repositories []Repository, units []*Unit, tip func(Repository) (string, error)) ([]Span, error) {
	out := []Span{}
	for _, r := range repositories {
		if r.Path == "" || r.Problem != "" || r.Head == "" ||
			r.From == "" && !slices.ContainsFunc(units, func(u *Unit) bool { return u.Repository == r.Name }) {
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
		in, err := contained(ctx, repositories[at].Path, u.Built.Commit, spans[i].From)
		if err != nil {
			return nil, err
		}
		if !in {
			out = append(out, u)
		}
	}
	return out, nil
}

// contained says whether the commit of is in the history of in, as the objects
// themselves say it: no replaced object is believed, and what git cannot say is
// an error.
func contained(ctx context.Context, repo, of, in string) (bool, error) {
	outside, err := tool.GitRead(ctx, repo, nil, "--no-replace-objects", "rev-list", "--max-count=1", of, "^"+in)
	if err != nil {
		return false, fmt.Errorf("read %s: git rev-list: %w", tool.Quoted(repo), err)
	}
	return len(bytes.TrimSpace(outside)) == 0, nil
}

// Begins says whether a review of the span read covers one of the same tip: it
// began no later.
func (a Answer) Begins(ctx context.Context, read, now Span) (bool, error) {
	if read.From == now.From {
		return true, nil
	}
	i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == now.Repository })
	if i < 0 || !objectName.MatchString(read.From) {
		return false, nil
	}
	// A recorded commit can be of a clone that is gone: it covers nothing.
	if _, err := tool.GitRead(ctx, a.Repositories[i].Path, nil, "--no-replace-objects", "cat-file", "-e", read.From+"^{commit}"); err != nil {
		return false, nil
	}
	return contained(ctx, a.Repositories[i].Path, read.From, now.From)
}

// Covers says whether a review that read these tips read all that was built and
// is in what is checked out: every tip is in it, and the commit of every unit
// that is built is in the tip of its repository.
func (a Answer) Covers(ctx context.Context, tips map[string]string) (bool, error) {
	repositories := map[string]Repository{}
	for _, r := range a.Repositories {
		repositories[r.Name] = r
	}
	for name, tip := range tips {
		r := repositories[name]
		if r.Path == "" || r.Head == "" || !objectName.MatchString(tip) {
			return false, nil
		}
		// A recorded tip can be of a clone that is gone: it covers nothing.
		if _, err := tool.GitRead(ctx, r.Path, nil, "--no-replace-objects", "cat-file", "-e", tip+"^{commit}"); err != nil {
			return false, nil
		}
		if in, err := contained(ctx, r.Path, tip, r.Head); err != nil || !in {
			return false, err
		}
	}
	for _, u := range a.Units {
		if !u.Built.Holds() || u.Built.Commit == "" {
			continue
		}
		tip := tips[u.Repository]
		if tip == "" {
			return false, nil
		}
		if in, err := contained(ctx, repositories[u.Repository].Path, u.Built.Commit, tip); err != nil || !in {
			return false, err
		}
	}
	return len(tips) > 0, nil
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
	gone  []goneUnit
	open  []openFinding
	asked []links.Asked // about those units, before
}

// A goneUnit is a unit the design no longer has, whose build is on a branch.
type goneUnit struct {
	Repository string `json:"repository"`
	Unit       string `json:"unit"`
}

// removed finds the builds on the branches of units that the design no longer
// has.
func (r *reviewing) removed() ([]goneUnit, error) {
	there := map[string]bool{}
	for _, u := range r.a.Units {
		there[u.ID] = true
	}
	out, seen := []goneUnit{}, map[string]bool{}
	for _, s := range r.spans {
		log, err := r.git(s.Repository, "log", "-z", "--format=%(trailers:key=Forma-Unit,valueonly,separator=%x2C)%x09%s", s.From+".."+s.Tip)
		if err != nil {
			return nil, err
		}
		for _, entry := range strings.Split(string(log), "\x00") {
			id, subject, _ := strings.Cut(entry, "\t")
			if id = strings.TrimSpace(id); id == "" || there[id] || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, goneUnit{s.Repository, tool.Line(strings.TrimPrefix(subject, "Build: "), tool.MaxName)})
		}
	}
	slices.SortFunc(out, func(a, b goneUnit) int {
		return strings.Compare(a.Repository+"\x00"+a.Unit, b.Repository+"\x00"+b.Unit)
	})
	return out, nil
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
			if n, err := r.size(s.Repository, object); err != nil || n > maxLinkTarget {
				return "", "it is, or goes through, a link whose target is no path", err
			}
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

// proven sorts the evals of the built units by what forma holds of them: those
// that do not pass; the commands of which it is not known whether they pass on
// the commits that are reviewed; and, since no command runs them again, the
// judged ones with no such pass and those that cannot be run. on is the commit
// of each repository that the recorded results are of.
func (r *reviewing) proven(on map[string]string) (failing, unknown, unjudged, notRun []string) {
	status := map[string]string{}
	current := r.a.Results != nil && r.a.Results.Graph == r.a.Graph
	if current {
		for _, x := range r.a.Results.Results {
			status[x.ID] = x.Status
		}
	}
	// The repositories that have moved since the recorded results.
	moved := map[string]bool{}
	for _, s := range r.spans {
		moved[s.Repository] = on[s.Repository] != s.Tip
	}
	holds := map[string]bool{}
	for _, u := range r.a.Units {
		holds[u.Unit] = u.Built.Holds()
	}
	seen := map[string]bool{}
	add := func(u *Unit, e Eval, shared bool) {
		missing := slices.ContainsFunc(e.Needs, func(name string) bool { return !holds[name] })
		// An accept line of another unit is this one's once all it needs is there.
		if seen[e.ID] || shared && missing {
			return
		}
		seen[e.ID] = true
		name := u.Unit + ": " + e.ID
		switch {
		case status[e.ID] == StatusFail:
			failing = append(failing, name)
		case e.Method == NotRun || missing:
			notRun = append(notRun, name)
		case current && !moved[u.Repository] && status[e.ID] == StatusPass:
		case e.Method == ByJudge:
			unjudged = append(unjudged, name)
		default:
			unknown = append(unknown, name)
		}
	}
	for _, u := range r.a.Units {
		if !u.Built.Holds() {
			continue
		}
		for _, e := range u.Evals {
			add(u, e, false)
		}
		for _, e := range u.Shared {
			add(u, e, true)
		}
	}
	return failing, unknown, unjudged, notRun
}

// standing names the repositories whose checkout is a build's branch, or
// detached at the tip of one: what that branch holds the review does not read.
// A build's branch that another branch holds is merged, and not named.
func (r *reviewing) standing() ([]string, error) {
	const builds = "refs/heads/" + BranchPrefix
	out := []string{}
	for _, repo := range r.a.Repositories {
		if repo.Path == "" || repo.Problem != "" || repo.Head == "" {
			continue
		}
		refs := func(args ...string) ([]string, error) {
			said, err := r.git(repo.Name, args...)
			return strings.Fields(string(said)), err
		}
		of := func(ref string) bool { return strings.HasPrefix(ref, builds) }
		on, err := refs("rev-parse", "--symbolic-full-name", "HEAD")
		if err == nil && slices.Equal(on, []string{"HEAD"}) {
			on, err = refs("for-each-ref", "--points-at="+repo.Head, "--format=%(refname)", "refs/heads/")
		}
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(on, of) {
			continue
		}
		holding, err := refs("for-each-ref", "--contains="+repo.Head, "--format=%(refname)", "refs/heads/")
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(holding, func(ref string) bool { return !of(ref) }) {
			what := "it"
			if slices.ContainsFunc(r.spans, func(s Span) bool { return s.Repository == repo.Name }) {
				what = "what that branch holds"
			}
			out = append(out, repo.Name+": its build branch is checked out, so "+what+" was not read")
		}
	}
	return out, nil
}

// NoUnit says of branches that no unit of the design is built on that they are
// not reviewed.
func NoUnit(spans []Span) string {
	var names []string
	for _, s := range spans {
		names = append(names, s.Repository)
	}
	return "The build branch of " + strings.Join(names, ", ") +
		" holds no unit of the design, as when the design no longer has them: it was not reviewed."
}

// Holds says whether a unit of the design is built on a span, which is what a
// review is paid for.
func (a Answer) Holds(ctx context.Context, spans []Span) (bool, error) {
	units, err := onBranch(ctx, a.Repositories, a.Units, spans)
	return len(units) > 0, err
}

type reviewTask struct {
	Task string `json:"task"`
	// Last says that this turn is the last: asking for more ends the review.
	Last         bool                 `json:"last"`
	Repositories []reviewedRepository `json:"repositories"`
	Units        []reviewedUnit       `json:"units"`
	SpecsLeftOut []string             `json:"specs_left_out"`
	EvalsLeftOut []string             `json:"evals_left_out"`
	EvalsMore    int                  `json:"evals_left_out_not_named,omitempty"`
	UnitsGone    []goneUnit           `json:"units_gone"`
	Opened       []openedFile         `json:"opened"`
	Open         []openFinding        `json:"open_findings,omitempty"`
	Decisions    []decided            `json:"decisions,omitempty"`
}

// The rooms of a task, in bytes: what does not fit in one is left out and named.
type rooms struct{ diff, specs, evals, opened, listing int }

// roomsAt are the rooms halved shift times.
func roomsAt(shift int) rooms {
	return rooms{reviewDiff >> shift, reviewSpecs >> shift, reviewEvals >> shift, reviewOpened >> shift, maxListing >> shift}
}

// named adds name to a list while it has room for it.
func named(list *[]string, more *int, size *int, limit int, name string) {
	if *size += len(name) + 3; *size > limit {
		*more++
		return
	}
	*list = append(*list, name)
}

// capped is a list as far as it fits, with how many names it leaves out.
func capped(list []string) []string {
	out, more, size := []string{}, 0, 0
	for _, name := range list {
		named(&out, &more, &size, maxListing, tool.Line(name, maxEvidenced))
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("and %d more", more))
	}
	return out
}

// difference fills in what changed in a span, with room bytes of the
// difference left and listing bytes for names, and gives every file that is
// left out. A submodule that moved is changed, whatever the repository says to
// ignore.
func (r *reviewing) difference(s Span, out *reviewedRepository, room *int, listing int) (left []string, err error) {
	raw, err := r.git(s.Repository, "diff-tree", "-r", "-z", "--no-renames", "--ignore-submodules=none", s.From, s.Tip)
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
		named(&out.Changed, &out.More, &names, listing, name)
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
				"--ignore-submodules=none", "--no-ext-diff", "--no-textconv", s.From, s.Tip, "--", name)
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
			named(&out.LeftOut, &out.LeftMore, &leftNames, listing, name)
		}
	}
	out.Diff = diff.String()
	return left, nil
}

// listing names the files at the tip of a span, in limit bytes.
func (r *reviewing) listing(s Span, out *reviewedRepository, limit int) error {
	raw, err := r.git(s.Repository, "ls-tree", "-r", "-z", "--name-only", "--full-tree", s.Tip)
	if err != nil {
		return err
	}
	size := 0
	for _, name := range strings.Split(string(raw), "\x00") {
		if name != "" {
			named(&out.Files, &out.FilesOut, &size, limit, name)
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

// encoded is a step's answer as it is written.
func encoded(v any) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return b.String(), nil
}

// view is the task of a turn that has asked for read, and what of the review's subject the reviewer has not been shown.
// The rooms are halved until the answer, escaped as it is written, fits.
func (r *reviewing) view(read []ref, last bool) (task string, notShown []string, err error) {
	var answer string // what review-look answers with the task
	// Measured as a turn that is not the last, which is the longer: what a turn
	// is shown does not depend on which it is.
	write := func(t reviewTask) (err error) {
		if task, err = encoded(t); err != nil {
			return err
		}
		task = strings.TrimSpace(task)
		answer, err = encoded(map[string]any{"task": task})
		return err
	}
	for shift := 0; shift <= 20; shift++ {
		t, unseen, err := r.at(read, roomsAt(shift))
		t.Open, t.Decisions = r.open, r.decisions()
		if err != nil {
			return "", nil, err
		}
		if err := write(t); err != nil {
			return "", nil, err
		}
		if len(answer) <= reviewOutput {
			t.Last = last
			if err := write(t); err != nil {
				return "", nil, err
			}
			return task, unseen, nil
		}
	}
	return "", nil, errors.New("the branch and the design are too large to be given to a reviewer")
}

// at is the task in rooms of one size.
func (r *reviewing) at(read []ref, in rooms) (reviewTask, []string, error) {
	t := reviewTask{Task: "review", Repositories: []reviewedRepository{}, Units: []reviewedUnit{},
		SpecsLeftOut: []string{}, EvalsLeftOut: []string{}, UnitsGone: r.gone, Opened: []openedFile{}}
	notShown := []string{}
	room := in.diff
	var left []ref
	for _, s := range r.spans {
		out := reviewedRepository{Name: s.Repository, Changed: []string{}, Files: []string{}, LeftOut: []string{}}
		if err := r.listing(s, &out, in.listing); err != nil {
			return t, nil, err
		}
		names, err := r.difference(s, &out, &room, in.listing)
		if err != nil {
			return t, nil, err
		}
		for _, name := range names {
			left = append(left, ref{s.Repository, name})
		}
		t.Repositories = append(t.Repositories, out)
	}
	room = in.specs
	for _, u := range r.units {
		out := reviewedUnit{Unit: u.Unit, Repository: u.Repository, Path: u.Path, State: u.Built.State, Evals: []reviewedEval{}}
		if len(u.Spec) <= room {
			out.Spec, room = u.Spec, room-len(u.Spec)
		} else {
			t.SpecsLeftOut = append(t.SpecsLeftOut, u.Unit)
			left = append(left, ref{"", u.Unit})
		}
		t.Units = append(t.Units, out)
	}
	// The failed evals of all units first, then the others, in one room.
	evals, size := []string{}, 0
	room = in.evals
	results := make([][]reviewedEval, len(r.units))
	for i, u := range r.units {
		results[i] = r.results(u)
	}
	for _, failed := range []bool{true, false} {
		for i := range r.units {
			for _, e := range results[i] {
				if (e.Status == StatusFail) != failed {
					continue
				}
				b, err := json.Marshal(e)
				if err != nil {
					return t, nil, err
				}
				if len(b) < room {
					t.Units[i].Evals, room = append(t.Units[i].Evals, e), room-len(b)-1
					continue
				}
				named(&t.EvalsLeftOut, &t.EvalsMore, &size, in.listing, e.ID)
				evals = append(evals, "the eval "+e.ID+" of "+r.units[i].Unit)
			}
		}
	}
	shown, seen := map[ref]bool{}, map[ref]bool{}
	room = in.opened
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
		if !shown[f] {
			notShown = append(notShown, f.said())
		}
	}
	return t, append(notShown, evals...), nil
}

// said names what a ref is of, as what was not shown.
func (f ref) said() string {
	if f.Repository == "" {
		return "the spec of " + f.Path
	}
	return f.Repository + ": " + f.Path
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
	ID       string     `json:"id,omitempty"` // by which a later reviewer names it
	Units    []string   `json:"units"`
	Blocking bool       `json:"blocking"`
	Title    string     `json:"title"`
	Detail   string     `json:"detail"`
	Evidence []Evidence `json:"evidence"`
	Quote    string     `json:"quote"`
	Plan     string     `json:"plan,omitempty"` // of the patch, as the reviewer has it
	Kind     string     `json:"kind,omitempty"`
	Note     string     `json:"note,omitempty"`
	Left     string     `json:"left,omitempty"` // why a patch of it was not made, when one was tried
	// Repeats is the name of what was asked before that the reviewer says it is.
	Repeats string `json:"repeats,omitempty"`
	// Of one that a person decides: how it stands when it was asked before, what
	// the person said when it was turned down, the name it is asked by, the
	// commits it was found at, what is asked, and the units when it names none.
	Standing string   `json:"standing,omitempty"`
	Said     string   `json:"said,omitempty"`
	Asked    string   `json:"asked,omitempty"`
	At       string   `json:"at,omitempty"`
	Draft    *Draft   `json:"draft,omitempty"`
	About    []string `json:"about,omitempty"`
}

// same reports whether two findings are one: the same words of the same units.
func (f Finding) same(g Finding) bool {
	sorted := func(units []string) []string { s := slices.Clone(units); slices.Sort(s); return s }
	return f.Title == g.Title && f.Detail == g.Detail && slices.Equal(sorted(f.Units), sorted(g.Units))
}

// An openFinding is one that was reported and not fixed, as a later reviewer is
// told of it.
type openFinding struct {
	ID     string   `json:"id"`
	Units  []string `json:"units"`
	Title  string   `json:"title"`
	Detail string   `json:"detail"`
	// A person has committed since: the reviewer says whether it is gone.
	Changed bool `json:"changed,omitempty"`
}

// spaced is a text with every run of white space as one space.
func spaced(s string) string { return strings.Join(strings.Fields(s), " ") }

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// passages are the lines a quote can be of: each paragraph, list item and row
// of a table of a spec, as one line. Headings, fences and the rulings of tables
// are none.
func passages(spec string) []string {
	var out []string
	var current []string
	end := func() {
		if len(current) > 0 {
			out, current = append(out, spaced(strings.Join(current, " "))), nil
		}
	}
	for _, line := range strings.Split(spec, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "#") || strings.HasPrefix(t, "```") || !strings.ContainsFunc(t, wordRune):
			end()
		case strings.HasPrefix(t, "|"):
			end()
			out = append(out, spaced(t))
		default:
			if listed(t) {
				end()
			}
			current = append(current, t)
		}
	}
	end()
	return out
}

// listed says whether a line starts an item of a list.
func listed(t string) bool {
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "+ ") {
		return true
	}
	rest := strings.TrimLeft(t, "0123456789")
	return len(rest) < len(t) && (strings.HasPrefix(rest, ". ") || strings.HasPrefix(rest, ") "))
}

// wholly says whether quote is in passage with no word of it cut at an end.
func wholly(passage, quote string) bool {
	first, _ := utf8.DecodeRuneInString(quote)
	last, _ := utf8.DecodeLastRuneInString(quote)
	for from := 0; ; from++ {
		i := strings.Index(passage[from:], quote)
		if i < 0 {
			return false
		}
		from += i
		before, _ := utf8.DecodeLastRuneInString(passage[:from])
		after, _ := utf8.DecodeRuneInString(passage[from+len(quote):])
		if !(wordRune(first) && wordRune(before)) && !(wordRune(last) && wordRune(after)) {
			return true
		}
	}
}

// quoted says whether a quote is long enough to count, and whether it is words
// of one passage of the spec, as it is or without the marks around it.
func quoted(spec, quote string) (long, found bool) {
	forms := []string{spaced(quote)}
	for _, marks := range [][2]string{{`"`, `"`}, {"'", "'"}, {"`", "`"}, {"“", "”"}, {"‘", "’"}} {
		if q := forms[0]; len(q) >= len(marks[0])+len(marks[1]) && strings.HasPrefix(q, marks[0]) && strings.HasSuffix(q, marks[1]) {
			forms = append(forms, strings.TrimSpace(q[len(marks[0]):len(q)-len(marks[1])]))
			break
		}
	}
	in := passages(spec)
	for _, q := range forms {
		n := 0
		for _, r := range q {
			if wordRune(r) {
				n++
			}
		}
		if n < minQuote {
			continue
		}
		long = true
		if slices.ContainsFunc(in, func(p string) bool { return wholly(p, q) }) {
			return true, true
		}
	}
	return long, false
}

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
		Evidence: []Evidence{}, Quote: line(f.Quote, maxFound),
		Plan: line(f.Plan, maxFound), Kind: KindDesign, Repeats: line(f.Repeats, tool.MaxName)}
	for i, e := range f.Evidence {
		if i < maxEvidence {
			out.Evidence = append(out.Evidence, Evidence{line(e.File, maxEvidenced), line(e.What, maxEvidenced)})
		}
	}
	switch {
	case len(unknown) > 0:
		out.Note = "it names " + strings.Join(unknown, ", ") + ", which this review holds no unit of"
	case len(units) > 1:
		out.Kind = KindBetween
	case len(units) == 1:
		switch long, found := quoted(specs[units[0]], f.Quote); {
		case found:
			out.Kind = KindCode
		case long:
			out.Note = "the quoted line is not in the spec of " + units[0]
		}
	}
	return out
}

// unasked says, of each finding whose code no repository of the review holds,
// how it can leave: no reviewer can be asked whether it is gone.
func (r *reviewing) unasked(findings []Finding) map[string]string {
	out := map[string]string{}
	for _, f := range findings {
		var repositories, branches []string
		reviewed := false
		for _, u := range r.a.Units {
			if slices.Contains(f.Units, u.Unit) && !slices.Contains(repositories, u.Repository) {
				repositories = append(repositories, u.Repository)
				reviewed = reviewed || slices.ContainsFunc(r.spans, func(s Span) bool { return s.Repository == u.Repository })
			}
		}
		if reviewed || len(repositories) == 0 {
			continue
		}
		// A build goes on only from a branch that holds all that is checked out,
		// the latest such: a new one, numbered after all there are.
		for _, repo := range r.a.Repositories {
			if slices.Contains(repositories, repo.Name) {
				branches = append(branches, fmt.Sprintf("%s%d of %s", BranchPrefix, repo.Last+1, repo.Name))
			}
		}
		out[f.ID] = fmt.Sprintf("its code is merged, so no reviewer can be asked whether it is gone. Unless lgs build patches it, "+
			"it stays until the design of %s changes, what requires it is merged too, or that repository is reviewed again: "+
			"make a branch %s from what is checked out there, commit on it (an empty commit when the code is mended already) "+
			"and check out your own branch again", strings.Join(f.Units, ", "), strings.Join(branches, ", "))
	}
	return out
}

// A verdict is what a review comes to.
type verdict struct {
	Ready bool     `json:"ready"`
	Why   string   `json:"why"` // why it is not ready
	Lines []string `json:"lines"`
}

// evidence is what a review comes to besides its findings.
type evidence struct {
	notShown, failing, unknown, unjudged, notRun []string
	broken                                       []string // units not checked, or failing, with a patched unit they require
	open, unfollowed                             []string // what Forma holds and no finding here is
	gone                                         []goneUnit
	cut                                          int               // blocking findings that were found and are not here
	unasked                                      map[string]string // by finding ID, how one no reviewer is asked of leaves
}

// reviewSaid words a review of these findings, the blocking first, of which
// the first listed are written out: what keeps the branch from being ready, the
// findings, and what the review was not shown.
func reviewSaid(findings []Finding, listed int, e evidence) verdict {
	blocking := 0
	for _, f := range findings {
		if f.Blocking {
			blocking++
		}
	}
	var reasons []string
	if len(e.failing) > 0 {
		reasons = append(reasons, "an eval does not pass on the final code ("+strings.Join(capped(e.failing), ", ")+")")
	}
	if len(e.unknown) > 0 {
		reasons = append(reasons, "it is not known whether the evals pass on the final code ("+strings.Join(capped(e.unknown), ", ")+")")
	}
	if len(e.broken) > 0 {
		reasons = append(reasons, "a unit that requires a patched one was not checked, or does not pass, with it ("+strings.Join(capped(e.broken), ", ")+")")
	}
	if len(e.open) > 0 {
		reasons = append(reasons, "what was asked in Forma is not decided ("+strings.Join(capped(e.open), ", ")+")")
	}
	if len(e.unfollowed) > 0 {
		reasons = append(reasons, "the change that follows from an answer in Forma is not made ("+strings.Join(capped(e.unfollowed), ", ")+")")
	}
	if len(e.notShown) > 0 {
		reasons = append(reasons, "part of the branch was not shown to the reviewer (named at the end)")
	}
	if e.cut > 0 {
		reasons = append(reasons, "the review found "+count(e.cut, "more blocking finding")+" than are kept, and is made again")
	}
	v := verdict{Ready: blocking == 0 && len(reasons) == 0}
	switch {
	case v.Ready:
		v.Lines = []string{"Review: no blocking finding."}
	case blocking > 0:
		v.Why = strings.Join(append([]string{count(blocking, "blocking finding")}, reasons...), "; ")
		v.Lines = []string{"Review: the branch is not ready to merge: " + v.Why + "."}
	default:
		v.Why = "no blocking finding in what it was shown, but " + strings.Join(reasons, "; ")
		v.Lines = []string{"Review: no blocking finding in what it was shown, but the branch is not ready to merge: " + strings.Join(reasons, "; ") + "."}
	}
	head, held := "", held(findings)
	for _, f := range findings[:listed] {
		now := "Other findings:"
		switch {
		case f.Blocking:
			now = "Blocking:"
		case f.Standing == standsDown:
			now = "Turned down before, so they block nothing:"
		}
		if now != head {
			head = now
			v.Lines = append(v.Lines, head)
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
		v.Lines = append(v.Lines, fmt.Sprintf("- %s (%s)", f.Title, what))
		if f.Detail != "" {
			v.Lines = append(v.Lines, "  "+f.Detail)
		}
		if f.Kind == KindCode {
			v.Lines = append(v.Lines, "  The spec says: "+f.Quote)
		}
		for _, e := range f.Evidence {
			v.Lines = append(v.Lines, "  In "+e.File+": "+e.What)
		}
		if f.Note != "" {
			v.Lines = append(v.Lines, "  Note: "+f.Note+".")
		}
		switch {
		case f.Standing == standsDown:
			v.Lines = append(v.Lines, "  In Forma: "+f.Asked+": "+f.Said)
		case f.Standing == standsDecided:
			v.Lines = append(v.Lines, "  Decided in Forma, and the change is not made: "+f.Asked)
		case designed(f) && f.Asked != "":
			v.Lines = append(v.Lines, "  For you to decide in Forma: "+f.Asked)
		case fixable(f) && held[f.Units[0]]:
			v.Lines = append(v.Lines, "  It is patched once you have decided what is asked about "+f.Units[0]+".")
		case f.Blocking && e.unasked[f.ID] != "":
			v.Lines = append(v.Lines, "  Note: "+e.unasked[f.ID]+".")
		}
	}
	if over := len(findings) - listed; over > 0 {
		v.Lines = append(v.Lines, fmt.Sprintf("%d more findings are not listed.", over))
	}
	if len(e.unjudged) > 0 {
		v.Lines = append(v.Lines, "These evals are judged, and no judgement of the code as it is stands: "+strings.Join(capped(e.unjudged), ", "))
	}
	if len(e.notRun) > 0 {
		v.Lines = append(v.Lines, "These evals cannot be run, and are not checked: "+strings.Join(capped(e.notRun), ", "))
	}
	if len(e.gone) > 0 {
		var names []string
		for _, u := range e.gone {
			names = append(names, u.Unit+" ("+u.Repository+")")
		}
		v.Lines = append(v.Lines, "The design no longer has these units, and the branch holds builds of them: "+strings.Join(capped(names), ", "))
	}
	if len(e.notShown) > 0 {
		v.Lines = append(v.Lines, "The review was not shown: "+strings.Join(capped(e.notShown), ", "))
	}
	return v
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
	// And of what an open finding names, merged or not: a patch needs its spec.
	if x.in.Prior != nil {
		for _, f := range x.in.Prior.Findings {
			for _, name := range f.Units {
				if !slices.Contains(names, name) && slices.ContainsFunc(a.Units, func(u *Unit) bool { return u.Unit == name }) {
					names = append(names, name)
				}
			}
		}
	}
	if len(names) > 0 {
		if a, refused, err = ask(names...); err != nil || refused != nil {
			return nil, refused, err
		}
		for i, u := range units {
			units[i] = a.Units[slices.IndexFunc(a.Units, func(w *Unit) bool { return w.Unit == u.Unit })]
		}
	}
	r := &reviewing{ctx: x.ctx, a: a, spans: spans, units: units}
	if r.gone, err = r.removed(); err != nil {
		return nil, nil, err
	}
	r.asked, err = x.t.links().Decided(x.ctx, a.project())
	return r, nil, err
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
	owed, err := r.a.Owes(x.ctx, x.in.Prior, r.spans, nil, r.asked)
	if err != nil {
		return nil, err
	}
	for i, f := range owed.findings() {
		if f.Blocking {
			r.open = append(r.open, openFinding{f.ID, f.Units, f.Title, f.Detail, i >= len(owed.Stays)})
		}
	}
	task, _, err := r.view(x.in.Read, x.in.Last)
	if err != nil {
		return nil, err
	}
	return map[string]any{"task": task}, nil
}

// reviewSettle decides what the reviewer's findings are.
func (x *step) reviewSettle() (any, error) {
	r, refused, err := x.review(x.in.Scope)
	if err != nil || refused != nil {
		return refused, err
	}
	_, notShown, err := r.view(x.in.Read, false)
	if err != nil {
		return nil, err
	}
	standing, err := r.standing()
	if err != nil {
		return nil, err
	}
	notShown = append(standing, notShown...)
	// What a last turn asked for and was never given.
	for _, f := range x.in.Unopened {
		if name := f.said(); !slices.Contains(notShown, name) {
			notShown = append(notShown, name)
		}
	}
	specs := r.specs()
	for _, a := range x.in.Looks {
		if a.Index >= 0 && a.Index < len(x.in.Findings) {
			x.in.Findings[a.Index] = x.in.Findings[a.Index].lookedAt(a, specs)
		}
	}
	owed, err := r.a.Owes(x.ctx, x.in.Prior, r.spans, x.in.Did, r.asked)
	if err != nil {
		return nil, err
	}
	findings := []Finding{}
	if x.in.Again {
		// No reviewer read anything: all that the recorded one found stands.
		findings = append(findings, slices.Concat(owed.Stays, owed.Asked, owed.Down)...)
	} else {
		for _, f := range owed.Stays {
			if f.Blocking {
				findings = append(findings, f)
			}
		}
		for _, f := range owed.Asked {
			if f.Blocking && !slices.Contains(x.in.Gone, f.ID) {
				findings = append(findings, f)
			}
		}
		findings = append(findings, owed.Down...)
		open := slices.Clone(findings)
		for _, f := range x.in.Findings {
			f.ID = ""
			if !x.in.Sorted {
				f = judged(f, specs)
			}
			if f = f.stands(r.a.Units, r.asked); !slices.ContainsFunc(open, func(o Finding) bool { return f.same(o) && (o.Blocking || !f.Blocking) }) {
				findings = append(findings, f)
			}
		}
	}
	for i, f := range findings {
		if f.At == "" {
			findings[i].At = r.foundAt(f)
		}
	}
	last := 0
	if x.in.Prior != nil {
		last = lastID(identified(x.in.Prior.Findings))
	}
	rank := func(f Finding) int {
		switch {
		case f.Blocking:
			return 0
		case f.Standing == standsDown:
			return 2
		}
		return 1
	}
	slices.SortStableFunc(findings, func(a, b Finding) int { return rank(a) - rank(b) })
	// Those that are new are numbered after all there were, in the order said.
	for i := range findings {
		if findings[i].ID == "" {
			last++
			findings[i].ID = "F" + strconv.Itoa(last)
		}
	}
	said := evidence{notShown: notShown, gone: r.gone, unasked: r.unasked(findings)}
	if x.in.Again && x.in.Prior != nil {
		said.cut = x.in.Prior.Cut
	}
	for _, p := range owed.Patches {
		for _, name := range p.Unchecked {
			if line := tool.Line(name, maxEvidenced); !slices.Contains(said.broken, line) {
				said.broken = append(said.broken, line)
			}
		}
	}
	said.failing, said.unknown, said.unjudged, said.notRun = r.proven(x.in.RecordedTips)
	said.open, said.unfollowed = besides(owed.Open, findings), besides(owed.Unfollowed, findings)
	units := []string{}
	for _, u := range r.units {
		units = append(units, u.Unit)
	}
	seen := map[string]string{}
	for _, repo := range r.a.Repositories {
		if repo.Base != "" {
			seen[repo.Name] = repo.Base
		}
	}
	for _, s := range r.spans {
		seen[s.Repository] = s.Tip
	}
	// Fewer findings are written out while the answer is too large.
	for listed := min(len(findings), maxFindings); ; listed-- {
		v := reviewSaid(findings, listed, said)
		cut := said.cut
		for _, f := range findings[listed:] {
			if f.Blocking {
				cut++
			}
		}
		fix, err := x.fixes(r, findings[:listed], held(findings))
		if err != nil {
			return nil, err
		}
		keys := map[string]string{}
		for _, u := range r.a.Units {
			keys[u.Unit] = u.Key
		}
		answer := map[string]any{"findings": findings[:listed], "not_shown": capped(notShown), "keys": keys, "seen": seen,
			"lines": v.Lines, "ready": v.Ready, "why": v.Why, "units": units, "fix": fix,
			"waits": owed.waits(), "open": append([]string{}, owed.Open...), "cut": cut,
			// Whether checking the evals again could change the verdict.
			"evals_open": len(said.failing)+len(said.unknown) > 0}
		text, err := encoded(answer)
		if err != nil {
			return nil, err
		}
		if len(text) <= reviewOutput || listed == 0 {
			return answer, nil
		}
	}
}

// planReview is what a plan says of its review.
type planReview struct {
	Hold float64 `json:"hold_usd"` // held back from the units
	Most float64 `json:"most_usd"` // the most the review may cost
	// A review is not started with less than it typically costs.
	Typical float64 `json:"typical_usd"`
	// Nothing is built and a recorded review stands: it is not made again. Fix
	// is that it has findings to patch.
	Again bool `json:"again,omitempty"`
	Fix   bool `json:"fix,omitempty"`
}

// reviewPlan is what a plan says of its review. The money for one is held back
// here, for every plan.
func reviewPlan(most, typical float64) *planReview {
	return &planReview{Hold: reviewHoldUSD, Most: most, Typical: typical}
}

// evalSize is about the bytes of an eval in a task.
func evalSize(e Eval) int { return len(e.ID) + len(cut(e.Text, maxEvalSaid)) + 60 }

// reviewEstimate is the typical cost of a review of units: its difference, specs
// and evals read once, and a second look at one finding.
func reviewEstimate(diff, specs, evals, units int) float64 {
	return math.Ceil((price.Turn(min(diff, reviewDiff)+min(specs, reviewSpecs)+min(evals, reviewEvals))+lookEstimate(diff, specs, units))*100) / 100
}
