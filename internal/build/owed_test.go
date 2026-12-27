package build

import (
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
	patch := func(hash string, titles ...string) commit {
		c := commit{hash: hash, unit: "ID-a", key: "1"}
		for _, title := range titles {
			c.findings = append(c.findings, strconv.Quote(title))
		}
		return c
	}
	person := commit{hash: "p"}
	titles := func(findings []Finding) string {
		var out []string
		for _, f := range findings {
			out = append(out, f.Title)
		}
		return strings.Join(out, " ")
	}
	for name, c := range map[string]struct {
		keys          map[string]string
		history       since
		stays, asked  string
		followed, gv  []string
		log           []commit
		owed, changed string
	}{
		"nothing since":          {keys: keys, stays: "code design between"},
		"a build's commits":      {keys: keys, history: since{commits: []commit{{hash: "c", unit: "ID-x", key: "1"}}}, stays: "code design between"},
		"a patch of it":          {keys: keys, history: since{commits: []commit{patch("c", "code")}}, stays: "design between"},
		"a patch of another":     {keys: keys, history: since{commits: []commit{patch("c", "other")}}, stays: "code design between"},
		"a person's commit":      {keys: keys, history: since{commits: []commit{person}}, asked: "code design between"},
		"a patch and a person":   {keys: keys, history: since{commits: []commit{person, patch("c", "code")}}, asked: "design between"},
		"the commits rewritten":  {keys: keys, history: since{rewritten: true}, asked: "code design between"},
		"the design of a unit":   {keys: map[string]string{"a": "0", "x": "1"}},
		"the design of another":  {keys: map[string]string{"a": "1", "x": "0"}, stays: "code design"},
		"a patch not followed":   {keys: keys, log: []commit{patch("c", "code")}, stays: "code design between", owed: "a c"},
		"a patch followed up":    {keys: keys, log: []commit{patch("c", "code")}, followed: []string{"c"}, stays: "code design between"},
		"known to give else":     {keys: keys, log: []commit{patch("c", "code")}, gv: []string{"c"}, stays: "code design between", owed: "a c", changed: "a"},
		"built again after it":   {keys: keys, log: []commit{{hash: "d", unit: "ID-a", key: "1"}, patch("c", "code")}, stays: "code design between", owed: "a c"},
		"followed once rebuilt":  {keys: keys, log: []commit{{hash: "d", unit: "ID-a", key: "1"}, patch("c", "code")}, followed: []string{"d"}, stays: "code design between"},
		"two patches":            {keys: keys, log: []commit{patch("d", "code"), patch("c", "code")}, stays: "code design between", owed: "a d", changed: "a"},
		"a patch of an old unit": {keys: keys, log: []commit{{hash: "c", unit: "ID-a", key: "0", findings: []string{`"code"`}}}, stays: "code design between"},
		"nothing requires it":    {keys: keys, log: []commit{{hash: "c", unit: "ID-x", key: "1", findings: []string{`"code"`}}}, stays: "code design between"},
	} {
		t.Run(name, func(t *testing.T) {
			stays, asked := owedFindings(all, c.keys, units, map[string]since{"desk": c.history})
			if titles(stays) != c.stays || titles(asked) != c.asked {
				t.Errorf("stays %q, asked %q", titles(stays), titles(asked))
			}
			var owed, changed []string
			for _, p := range owedPatches(units, map[string][]commit{"desk": c.log}, c.followed, c.gv) {
				owed = append(owed, p.Unit+" "+p.Commit)
				if p.Changed {
					changed = append(changed, p.Unit)
				}
			}
			if got := strings.Join(owed, ", "); got != c.owed || strings.Join(slices.Clone(changed), " ") != c.changed {
				t.Errorf("owed %q, changed %q", got, changed)
			}
		})
	}
}
