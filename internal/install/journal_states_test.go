package install

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// found are the runs in every database file of the home: the live ones and
// those of every copy.
func (f fixture) found(t *testing.T) []string {
	t.Helper()
	paths := []string{f.path(engine), f.path(store)}
	for _, name := range []string{engineCopy, storeCopy} {
		more, err := filepath.Glob(f.path(copiesDir + "/*/" + name))
		if err != nil {
			t.Fatal(err)
		}
		// A copy that did not finish is no place a run can be kept.
		for _, p := range more {
			if _, err := os.Stat(filepath.Join(filepath.Dir(p), metaName)); err == nil {
				paths = append(paths, p)
			}
		}
	}
	var all []string
	for _, p := range paths {
		if isFile(p) {
			all = append(all, strings.Fields(runs(t, p))...)
		}
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// Killed in each state of the journal of going back, then worked in, then each
// thing a person may do next: every run is still somewhere, and what stands is
// what the installed release opens, or the journal says it is owed.
func TestEveryStateOfGoingBackSurvives(t *testing.T) {
	// The step and which time it is reached: a copy for going forward, the
	// switch with the journal written, and each step of putting the copy in
	// place, the last with the engine's database replaced and then both.
	states := []struct {
		step string
		time int
	}{
		{"journal", 1}, {"current", 1}, {"folders", 1}, {"manifest", 1},
		{"copy", 1}, {"aside-copied", 1}, {"staged", 1}, {"restoring", 1}, {"restored", 1}, {"restored", 2},
	}
	next := map[string][]int{
		"install the older": {1}, "install the newer": {2}, "update": {3},
		"older, newer": {1, 2}, "newer, older": {2, 1}, "update, older": {3, 1}, "check": nil,
	}
	for _, s := range states {
		for what, releases := range next {
			t.Run(s.step+" "+strconv.Itoa(s.time)+", "+what, func(t *testing.T) {
				f := twoReleases(t)
				seen := 0
				old := reached
				t.Cleanup(func() { reached = old })
				reached = func(step string) error {
					if step == s.step {
						if seen++; seen == s.time {
							return errKilled
						}
					}
					return nil
				}
				err := f.to(t, "1", schema("1", 1))
				reached = old
				if err == nil {
					t.Fatal("not killed")
				}
				// Whoever runs now writes where its Centurion can.
				database(t, f.path(engine), "INSERT INTO runs VALUES('LATER')")
				before := f.found(t)
				keeps := func() {
					t.Helper()
					now := f.found(t)
					for _, r := range before {
						if !slices.Contains(now, r) {
							t.Errorf("%s is nowhere: %v then %v", r, before, now)
						}
					}
				}
				if releases == nil {
					f.problems(t, releaseDir(t, "1", schema("1", 1)))
					keeps()
					return
				}
				for _, n := range releases {
					rel := strconv.Itoa(n)
					f.install(t, rel, schema(rel, n))
					keeps()
					if got := userVersion(t, f.path(engine)); got > n {
						t.Errorf("release %d installed over schema %d", n, got)
					}
				}
				if _, err := os.Stat(f.path(copiesDir + "/" + restoreName)); err == nil {
					t.Error("the journal stays")
				}
				all, err := f.installer("").copies()
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					if got := userVersion(t, filepath.Join(c.dir, engineCopy)); c.Kind == beforeUpdate && strconv.Itoa(got) > c.Centurion {
						t.Errorf("a copy said to be of Centurion %s holds schema %d", c.Centurion, got)
					}
				}
			})
		}
	}
}
