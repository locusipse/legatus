package install

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// found are the runs in every database file of the home: the live ones and
// those of every backup.
func (f fixture) found(t *testing.T) []string {
	t.Helper()
	paths := []string{f.path(engine), f.path(store)}
	for _, name := range []string{"engine.db", "store.db"} {
		more, err := filepath.Glob(f.path("centurion/data/backups/*/" + name))
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, more...)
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

// Killed at each step of going back, then worked in, then each thing a person
// may do next: every run is still somewhere.
func TestEveryStateOfGoingBackSurvives(t *testing.T) {
	// Each pair also covers its first alone.
	next := map[string][]int{"older, newer": {1, 2}, "newer, older": {2, 1}, "update, older": {3, 1}}
	for _, step := range []string{"journal", "manifest", "restoring"} {
		for what, releases := range next {
			t.Run(step+", "+what, func(t *testing.T) {
				f := twoReleases(t)
				killAt(t, step, func() error { return f.to(t, "1", schema("1", 1)) })
				database(t, f.path(engine), "INSERT INTO runs VALUES('LATER')")
				before := f.found(t)
				for _, n := range releases {
					rel := strconv.Itoa(n)
					f.install(t, rel, schema(rel, n))
					now := f.found(t)
					for _, r := range before {
						if !slices.Contains(now, r) {
							t.Errorf("%s is nowhere: %v then %v", r, before, now)
						}
					}
				}
			})
		}
	}
}
