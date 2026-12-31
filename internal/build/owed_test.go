package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// What a branch owes, case by case: what leaves, and for what reason.
func TestWhatABranchOwes(t *testing.T) {
	unit := func(name, key string, waits ...string) *Unit {
		u := &Unit{Unit: name, ID: "ID-" + name, Key: key, Repository: "desk", Waits: waits}
		u.Built.State = stateBuilt
		return u
	}
	units := []*Unit{unit("a", "1"), unit("b", "1", "a"), unit("x", "1")}
	keys := map[string]string{"a": "1", "b": "1", "x": "1"}
	code := Finding{Units: []string{"a"}, Blocking: true, Title: "code", Kind: KindCode}
	design := Finding{Units: []string{"a"}, Blocking: true, Title: "design", Kind: KindDesign}
	between := Finding{Units: []string{"a", "x"}, Blocking: true, Title: "between", Kind: KindBetween}
	all := []Finding{code, design, between}
	// b built on the commit that built a, before any patch of it.
	built := commit{Hash: "a0", Unit: "ID-a", Key: "1"}
	patch := func(hash string, titles ...string) commit {
		c := commit{Hash: hash, Unit: "ID-a", Key: "1"}
		for _, title := range titles {
			c.Findings = append(c.Findings, strconv.Quote(title))
		}
		return c
	}
	person := commit{Hash: "p"}
	titles := func(findings []Finding) string {
		var out []string
		for _, f := range findings {
			out = append(out, f.Title)
		}
		return strings.Join(out, " ")
	}
	yes, no := true, false
	answer := func(commit string, changed *bool) Did {
		return Did{Unit: "a", State: "patched", Commit: commit, Changed: changed}
	}
	checked := func(state, on string) []Did {
		return []Did{{Unit: "b", State: state, On: map[string]string{"desk": on}}}
	}
	for name, c := range map[string]struct {
		keys          map[string]string
		history       since
		merged        []string
		stays, asked  string
		log           []commit // newest first
		did           []Did
		landed        bool // the patches are merged
		gone          bool // the repository is not in the review
		owed, changed string
	}{
		"nothing since":         {keys: keys, stays: "code design between"},
		"a build's commits":     {keys: keys, history: since{Commits: []commit{{Hash: "c", Unit: "ID-x", Key: "1"}}}, stays: "code design between"},
		"a patch of it":         {keys: keys, history: since{Commits: []commit{patch("c", "code")}}, stays: "design between"},
		"a patch of another":    {keys: keys, history: since{Commits: []commit{patch("c", "other")}}, stays: "code design between"},
		"a person's commit":     {keys: keys, history: since{Commits: []commit{person}}, asked: "code design between"},
		"a patch and a person":  {keys: keys, history: since{Commits: []commit{person, patch("c", "code")}}, asked: "design between"},
		"the commits rewritten": {keys: keys, history: since{Rewritten: true}, asked: "code design between"},
		// No reviewer can look into a repository that is not in the review.
		"a person's, not reviewed":               {keys: keys, history: since{Commits: []commit{person}}, gone: true, stays: "code design between"},
		"the design of a unit":                   {keys: map[string]string{"a": "0", "x": "1"}},
		"the design of another":                  {keys: map[string]string{"a": "1", "x": "0"}, stays: "code design"},
		"merged, with what requires it unmerged": {keys: keys, merged: []string{"a", "x"}, stays: "code design between"},
		"merged, with what requires it":          {keys: keys, merged: []string{"a", "b"}, stays: "between"},
		"all merged":                             {keys: keys, merged: []string{"a", "b", "x"}},

		"only its build":          {keys: keys, stays: "code design between", log: []commit{built}},
		"a patch not followed":    {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, owed: "a c"},
		"a patch after a check":   {keys: keys, stays: "code design between", log: []commit{patch("c"), built}, owed: "a c"},
		"checked with it":         {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, did: checked("holds", "c")},
		"checked before it":       {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, did: checked("holds", "a0"), owed: "a c"},
		"a check that failed":     {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, did: checked("failed", "c"), owed: "a c"},
		"it gives what it gave":   {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, did: []Did{answer("c", &no)}},
		"a no of the later one":   {keys: keys, stays: "code design between", log: []commit{patch("d", "code"), patch("c", "code"), built}, did: []Did{answer("d", &no)}, owed: "a c"},
		"known to give else":      {keys: keys, stays: "code design between", log: []commit{patch("c", "code"), built}, did: []Did{answer("c", &yes)}, owed: "a c", changed: "a"},
		"two patches":             {keys: keys, stays: "code design between", log: []commit{patch("d", "code"), patch("c", "code"), built}, owed: "a d", changed: "a"},
		"two, checked with both":  {keys: keys, stays: "code design between", log: []commit{patch("d", "code"), patch("c", "code"), built}, did: checked("built", "d")},
		"two, checked with one":   {keys: keys, stays: "code design between", log: []commit{patch("d", "code"), patch("c", "code"), built}, did: checked("holds", "c"), owed: "a d"},
		"a patch of an old unit":  {keys: keys, stays: "code design between", log: []commit{{Hash: "c", Unit: "ID-a", Key: "0", Findings: []string{`"code"`}}}},
		"nothing requires it":     {keys: keys, stays: "code design between", log: []commit{{Hash: "c", Unit: "ID-x", Key: "1", Findings: []string{`"code"`}}}},
		"merged with what reads":  {keys: keys, log: []commit{patch("c", "code"), built}, merged: []string{"a", "b"}, landed: true, stays: "between"},
		"merged, what reads not":  {keys: keys, log: []commit{patch("c", "code"), built}, merged: []string{"a"}, landed: true, stays: "code design between", owed: "a c"},
		"what reads it is merged": {keys: keys, log: []commit{patch("c", "code"), built}, merged: []string{"b"}, stays: "code design between", owed: "a c"},
	} {
		t.Run(name, func(t *testing.T) {
			merged := map[string]bool{}
			for _, unit := range c.merged {
				merged[unit] = true
			}
			stays, asked := owedFindings(all, c.keys, units, merged, map[string]since{"desk": c.history}, map[string]bool{"desk": !c.gone})
			if titles(stays) != c.stays || titles(asked) != c.asked {
				t.Errorf("stays %q, asked %q", titles(stays), titles(asked))
			}
			at := func(hash string) int { return slices.IndexFunc(c.log, func(x commit) bool { return x.Hash == hash }) }
			has := func(_, of, in string) bool { return at(in) >= 0 && at(of) >= at(in) }
			var owed, changed []string
			for _, p := range owedPatches(units, map[string][]commit{"desk": c.log}, c.did, merged, has, func(string, string) bool { return c.landed }) {
				owed = append(owed, p.Unit+" "+p.Commit)
				if p.Changed {
					changed = append(changed, p.Unit)
				}
			}
			if got := strings.Join(owed, ", "); got != c.owed || strings.Join(changed, " ") != c.changed {
				t.Errorf("owed %q, changed %q", got, changed)
			}
		})
	}
}

// Two findings of one title in one unit: a commit answers them only when it
// names the title that often, and then both.
func TestFindingsOfOneTitle(t *testing.T) {
	u := &Unit{Unit: "a", ID: "ID-a", Key: "1", Repository: "desk"}
	u.Built.State = stateBuilt
	same := Finding{Units: []string{"a"}, Blocking: true, Title: "same", Kind: KindCode}
	for lines, want := range map[int]int{1: 2, 2: 0} {
		c := commit{Hash: "c", Unit: "ID-a", Key: "1", Findings: slices.Repeat([]string{`"same"`}, lines)}
		stays, _ := owedFindings([]Finding{same, same}, nil, []*Unit{u}, nil, map[string]since{"desk": {Commits: []commit{c}}}, nil)
		if len(stays) != want {
			t.Errorf("%d lines: %d stay", lines, len(stays))
		}
	}
}

// A case is one way the parts of what is owed come together.
type owedCase struct {
	two                   bool // the dependent is in a repository of its own
	mergedDesk, mergedTwo bool
	rewritten, finished   bool
	patches               int
	sameTitle             bool
}

// Every combination of one or two repositories, none, one or both merged,
// history kept or rewritten, a unit run that ended or died, one or two patches,
// and findings of one title or two: what a review of a finished state says is
// owed, on real repositories. It is never nothing while something is owed, and
// whatever is owed is in reach of the next build.
func TestWhatIsOwedInEveryCombination(t *testing.T) {
	var cases []owedCase
	flags := []bool{false, true}
	for _, two := range flags {
		for _, desk := range flags {
			for _, other := range flags {
				if other && !two {
					continue
				}
				for _, rewritten := range flags {
					for _, finished := range flags {
						for _, patches := range []int{1, 2} {
							for _, same := range flags {
								cases = append(cases, owedCase{two, desk, other, rewritten, finished, patches, same})
							}
						}
					}
				}
			}
		}
	}
	if len(cases) != 96 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			t.Parallel()
			c.check(t)
		})
	}
}

func (c owedCase) check(t *testing.T) {
	root := realDir(t)
	commitOf := func(dir, unit string, titles ...string) string {
		message := "Build: " + unit + "\n\n" + unitTrailer + "ID-" + unit + "\n" + keyTrailer + "1\n"
		for _, title := range titles {
			message += findingTrailer + strconv.Quote(title) + "\n"
		}
		file := filepath.Join(dir, unit)
		old, _ := os.ReadFile(file)
		if err := os.WriteFile(file, append(old, 'x'), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-qm", message)
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	repository := func(name string) string {
		dir := newRepository(t, filepath.Join(root, name))
		gitIn(t, dir, "checkout", "-qb", "forma/build-1")
		return dir
	}
	desk := repository("desk")
	other, otherName := desk, "desk"
	model := commitOf(desk, "model")
	if c.two {
		other, otherName = repository("two"), "two"
	}
	search := commitOf(other, "search")
	tips := map[string]string{"desk": gitIn(t, desk, "rev-parse", "HEAD"), otherName: search}

	first, second := "one", "two"
	if c.sameTitle {
		second = first
	}
	finding := func(title, detail string) Finding {
		return Finding{Units: []string{"model"}, Blocking: true, Title: title, Detail: detail, Kind: KindCode}
	}
	prior := &Recorded{Tips: tips, Keys: map[string]string{"model": "1", "search": "1"},
		Findings: []Finding{finding(first, "first"), finding(second, "second")}}
	for _, title := range []string{first, second}[:c.patches] {
		model = commitOf(desk, "model", title)
	}
	var did []Did
	if c.finished {
		changed := true
		on := map[string]string{"desk": model}
		if c.two {
			on["two"] = search
		} else {
			on["desk"] = gitIn(t, desk, "rev-parse", "HEAD")
		}
		did = []Did{{Unit: "model", State: "patched", Commit: model, Changed: &changed}, {Unit: "search", State: "holds", On: on}}
	}
	if c.rewritten {
		// The whole branch is rebased: every commit of it, the one the review read too.
		gitIn(t, desk, "checkout", "-q", "main")
		gitIn(t, desk, "commit", "-qm", "since", "--allow-empty")
		gitIn(t, desk, "checkout", "-q", "forma/build-1")
		gitIn(t, desk, "rebase", "-q", "--keep-empty", "--force-rebase", "main")
		model = gitIn(t, desk, "log", "-1", "--format=%H", "--grep=^"+unitTrailer+"ID-model")
		if !c.two {
			search = gitIn(t, desk, "log", "-1", "--format=%H", "--grep=^"+unitTrailer+"ID-search")
		}
	}

	a := Answer{}
	for _, name := range []string{"desk", "two"}[:len(tips)] {
		dir := filepath.Join(root, name)
		branch := gitIn(t, dir, "rev-parse", "HEAD")
		gitIn(t, dir, "checkout", "-q", "main")
		if name == "desk" && c.mergedDesk || name == "two" && c.mergedTwo {
			gitIn(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
		}
		a.Repositories = append(a.Repositories, Repository{Name: name, Path: dir, Head: gitIn(t, dir, "rev-parse", "HEAD"),
			Base: branch, From: "forma/build-1"})
	}
	unit := func(name, repository, commit string, waits ...string) *Unit {
		return &Unit{Unit: name, ID: "ID-" + name, Key: "1", Repository: repository, Waits: waits,
			Built: Built{State: stateBuilt, Commit: commit}}
	}
	a.Units = []*Unit{unit("model", "desk", model), unit("search", otherName, search, "model")}

	ctx := context.Background()
	spans, err := a.Unmerged(ctx)
	if err != nil {
		t.Fatal(err)
	}
	owed, err := a.Owes(ctx, prior, spans, did, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Desk holds the model, and in one repository search too.
	modelMerged := c.mergedDesk
	searchMerged := c.mergedDesk && !c.two || c.mergedTwo
	allMerged := modelMerged && searchMerged
	var want []string // the findings still owed, by their detail
	switch {
	case allMerged:
	case c.rewritten && c.mergedDesk:
		// Nor can a reviewer look into desk, which is merged: both stay.
		want = []string{"stays first", "stays second"}
	case c.rewritten:
		// No patch of a rewritten history counts: the reviewer is asked.
		want = []string{"asked first", "asked second"}
	case c.sameTitle:
		// A line of a title that two have says which of neither.
		want = []string{"stays first", "stays second"}
	case c.patches == 1:
		want = []string{"stays second"}
	}
	var got []string
	for _, f := range owed.Stays {
		got = append(got, "stays "+f.Detail)
	}
	for _, f := range owed.Asked {
		got = append(got, "asked "+f.Detail)
	}
	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
	// A patch is followed up only by a run that ended, with the commit that is
	// there now.
	wantPatch := !allMerged && (!c.finished || c.rewritten)
	if got := len(owed.Patches) == 1; got != wantPatch {
		t.Errorf("patches %+v, want one: %v", owed.Patches, wantPatch)
	}

	// Never stuck: with something owed there is a branch to review, and the
	// patch has a unit to check and, unless it is known, a commit to ask about.
	if len(owed.Stays)+len(owed.Asked)+len(owed.Patches) == 0 {
		return
	}
	if holds, err := a.Holds(ctx, spans); err != nil || !holds {
		t.Fatal("owed, and nothing to review", holds, err)
	}
	if !wantPatch {
		return
	}
	p := owed.Patches[0]
	pending := (&step{u: a}).pending(owed)
	var steps []string
	for _, wave := range pending {
		for _, u := range wave {
			switch {
			case u.Ask && u.Asked == p.Commit:
				steps = append(steps, "ask "+u.Unit)
			case u.Gave:
				steps = append(steps, "gave "+u.Unit)
			case u.Through:
				steps = append(steps, "check "+u.Unit)
			}
		}
	}
	if len(steps) != 2 || steps[1] != "check search" || !slices.Equal(p.Unchecked, []string{"search"}) {
		t.Errorf("%+v: the next build would %q", p, steps)
	}
}
