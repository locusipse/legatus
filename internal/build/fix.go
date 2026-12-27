package build

// Fixing what a review found: which units are patched and which require them,
// what a patch's builder is given, and the question whether a patch changed
// what a unit gives to others.

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// The limits of fixing.
const (
	// fixRounds is how many times a run fixes and reviews again.
	fixRounds = 2
	// maxPatched is the most findings one patch is given.
	maxPatched = 10
	// maxSaid is how much of a builder's reason for making no patch is kept.
	maxSaid = 600
)

// fixable reports whether a finding is one that is patched: it blocks, and it
// is the code of one unit that breaks a line of its spec.
func fixable(f Finding) bool { return f.Blocking && f.Kind == KindCode && len(f.Units) == 1 }

// A fixUnit is a unit a round of fixing may work on: one with findings, or one
// that requires such a unit.
type fixUnit struct {
	Unit       string   `json:"unit"`
	Repository string   `json:"repository"`
	Base       string   `json:"base"`     // where the branch starts, when there is none
	Was        string   `json:"was"`      // its commit
	Waits      []string `json:"waits"`    // what it requires directly, of the units here
	Required   bool     `json:"required"` // a built unit requires it
	Findings   []fixed  `json:"findings"`
	Typical    float64  `json:"typical_usd"`
}

// fixed is what a patch is told of a finding.
type fixed struct {
	Title    string     `json:"title"`
	Detail   string     `json:"detail"`
	Quote    string     `json:"quote"`
	Plan     string     `json:"plan"`
	Evidence []Evidence `json:"evidence"`
}

// patchEstimate is the typical cost of one patch: one turn of the builder, and
// one of the judge where evals need one, each with the spec, the names of the
// files and the unit's code.
func patchEstimate(spec, names, code int, judged bool) float64 {
	turns := 1.0
	if judged {
		turns++
	}
	return math.Ceil(turns*price.Turn(spec+min(names, maxListing)+min(code, maxOpened))*100) / 100
}

func judgedUnit(u *Unit) bool {
	return slices.ContainsFunc(u.Evals, func(e Eval) bool { return e.Method == ByJudge })
}

// fixes are the units a round would work on, in waves: those with a finding
// that is patched, and every built unit that requires one of them, also through
// others. Units of one wave do not require each other.
func (x *step) fixes(r *reviewing, findings []Finding) ([][]fixUnit, error) {
	of := map[string][]fixed{}
	for _, f := range findings {
		if fixable(f) && len(of[f.Units[0]]) < maxPatched {
			of[f.Units[0]] = append(of[f.Units[0]], fixed{f.Title, f.Detail, f.Quote, f.Plan, f.Evidence})
		}
	}
	in := map[string]bool{}
	specs := map[string]*Unit{}
	for _, u := range r.units {
		specs[u.Unit] = u
		if of[u.Unit] != nil && u.Built.holds() {
			in[u.Unit] = true
		}
	}
	for grew := true; grew; {
		grew = false
		for _, u := range r.a.Units {
			if !in[u.Unit] && u.Built.holds() && slices.ContainsFunc(u.Waits, func(w string) bool { return in[w] }) {
				in[u.Unit], grew = true, true
			}
		}
	}
	var todo []*Unit
	for _, u := range r.a.Units {
		if in[u.Unit] {
			todo = append(todo, u)
		}
	}
	out := [][]fixUnit{}
	for _, wave := range Waves(todo) {
		var units []fixUnit
		for _, u := range wave {
			f := fixUnit{Unit: u.Unit, Repository: u.Repository, Was: u.Built.Commit, Waits: []string{}, Findings: []fixed{},
				Required: slices.ContainsFunc(r.a.Units, func(w *Unit) bool { return w.Built.holds() && slices.Contains(w.Waits, u.Unit) })}
			for _, repo := range r.a.Repositories {
				if repo.Name == u.Repository {
					f.Base = repo.Base
				}
			}
			for _, w := range u.Waits {
				if in[w] {
					f.Waits = append(f.Waits, w)
				}
			}
			if branch := specs[u.Unit]; branch != nil && of[u.Unit] != nil {
				f.Findings = of[u.Unit]
				var tip string
				for _, s := range r.spans {
					if s.Repository == u.Repository {
						tip = s.Tip
					}
				}
				size, err := files(r.ctx, r.dir(u.Repository), tip, u.Path)
				if err != nil {
					return nil, err
				}
				f.Typical = patchEstimate(len(branch.Spec), size[0], size[1], judgedUnit(u))
			}
			units = append(units, f)
		}
		out = append(out, units)
	}
	return out, nil
}

// own are the files of a unit that are in a worktree: those its builds wrote,
// and those at or under its path. A patch's builder is given them from the
// start, as far as they fit.
func (x *step) own(u *Unit, repo Repo, w Worktree) ([]string, error) {
	records, err := x.records("", "")
	if err != nil {
		return nil, err
	}
	names := slices.Clone(records[u.ID].Files)
	list, err := repo.git("ls-tree", "-r", "-z", "--name-only", "--full-tree", w.Head)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(list, "\x00") {
		if name != "" && Owns(x.all, u, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(name string) bool {
		_, err := os.Lstat(filepath.Join(w.Path, name))
		return !filepath.IsLocal(name) || err != nil
	}), nil
}

// A changedFile is a file as it was before a patch and after it; "" is that it
// was not there.
type changedFile struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// gives gives the task of the question whether a patch changed what a unit
// gives to others: the unit's spec, and each file the patch's commit changed as
// it was and as it is. in.Base is that commit. When not all of it can be given,
// no task is, and the change counts.
func (x *step) gives(u *Unit, repo Repo) (any, error) {
	list, err := repo.diff(x.in.Base+"^", x.in.Base)
	if err != nil {
		return nil, err
	}
	var required []string
	for _, w := range x.all {
		if slices.Contains(w.Waits, u.Unit) {
			required = append(required, w.Unit)
		}
	}
	all := map[string]any{"left_out": true}
	var out []changedFile
	rooms := map[string]int{x.in.Base + "^": maxOpened, x.in.Base: maxOpened}
	for _, c := range list {
		f := changedFile{Path: c.path}
		for at, into := range map[string]*string{x.in.Base + "^": &f.Before, x.in.Base: &f.After} {
			if at == x.in.Base && c.status == "D" || at != x.in.Base && c.status == "A" {
				continue
			}
			size, err := repo.git("cat-file", "-s", at+":"+c.path)
			if err != nil {
				return all, nil // as for a submodule
			}
			n, err := strconv.Atoi(size)
			if err != nil {
				return nil, err
			}
			if n > maxFile || n > rooms[at] {
				return all, nil
			}
			// As it is, to its last byte.
			content, err := tool.GitRead(x.ctx, repo.Dir, nil, "--no-replace-objects", "cat-file", "blob", at+":"+c.path)
			if err != nil {
				return nil, fmt.Errorf("read %s: git cat-file: %w", tool.Quoted(repo.Dir), err)
			}
			if !text(content) {
				return all, nil
			}
			*into, rooms[at] = string(content), rooms[at]-n
		}
		out = append(out, f)
	}
	task, err := encoded(struct {
		Task     string        `json:"task"`
		Unit     string        `json:"unit"`
		Spec     string        `json:"spec"`
		Required []string      `json:"required_by"`
		Files    []changedFile `json:"files"`
	}{"gives", u.Unit, u.Spec, required, out})
	if err != nil {
		return nil, err
	}
	return map[string]any{"task": strings.TrimSpace(task), "left_out": false}, nil
}

// said is a model's text as a line of a result.
func said(s string) string { return tool.Line(s, maxSaid) }
