package install

import (
	"context"
	"errors"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// A Centurion with no check is said to have none, not shown refusing an option,
// and is still asked about.
func TestACenturionWithoutTheCheckIsSaidInPlainWords(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	t.Setenv("FAKE_OLD_CENTURION", "1")
	said, err := f.update(t, func(*Installer) {})
	if !errors.Is(err, ErrNotGoneOn) {
		t.Fatal(err)
	}
	if !strings.Contains(said, "the Centurion of release 2 has no check of the installed workflows, so what would stop working is not known") {
		t.Error(said)
	}
	for _, raw := range []string{"exit status", "unrecognized option"} {
		if strings.Contains(said, raw) {
			t.Error(said)
		}
	}
}

// The notices are short, one line for each workflow, and nothing is left out.
func TestTheNoticesAreShort(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	runs := func(name, ids string) string {
		return `{"name":"` + name + `","version":1,"asks":true,"say":["x"],"waiting_runs":[` + ids + `]}`
	}
	f.answering(t, "", stopping+","+runs("legatus/build", `{"run":"R-1","status":"waiting"},{"run":"R-2","status":"running"}`)+","+
		runs("legatus/assess", `{"run":"R-3","status":"waiting"}`))
	said, _ := f.update(t, func(*Installer) {})
	for _, want := range []string{
		"  legatus/build@1, which may not go on as it is: R-1 (waiting), R-2 (running)\n",
		"  legatus/assess@1, which may not go on as it is: R-3 (waiting)\n",
		"  legatus/build@1, legatus/assess@1",
	} {
		if !strings.Contains(said+"\n", want) {
			t.Errorf("%q is not said:\n%s", want, said)
		}
	}
	// What is to be decided comes first.
	if strings.Index(said, "for you to decide") > strings.Index(said, "R-1") {
		t.Error(said)
	}
}

// The question says what going on does.
func TestTheQuestionSaysWhatGoingOnDoes(t *testing.T) {
	asked := func(f fixture, dir string) (does string) {
		in := f.installer(dir)
		in.Ask = func(_ context.Context, d string) bool { does = d; return false }
		if _, err := in.Install(t.Context()); !errors.Is(err, ErrNotGoneOn) {
			t.Fatal(err)
		}
		return does
	}
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	f.answering(t, stopping, "")
	if got := asked(f, releaseDir(t, "2", fake.Standard("2"))); got != "" {
		t.Errorf("without a database: %q", got)
	}
	f.run(t, 1, "a")
	if got := asked(f, releaseDir(t, "2", fake.Standard("2"))); got != "Centurion's database is backed up first, and the runs that wait are kept." {
		t.Errorf("update: %q", got)
	}
	// Over a database that uninstall kept, a backup may not be needed.
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.answering(t, stopping, "")
	if got := asked(f, releaseDir(t, "2", fake.Standard("2"))); got != "Centurion's database and the runs that wait are kept." {
		t.Errorf("a kept database: %q", got)
	}
	back := twoReleases(t)
	back.answering(t, stopping, "")
	if got := asked(back, releaseDir(t, "1", schema("1", 1))); got != "Centurion's database is put back from the backup named above, and what stands now is set aside." {
		t.Errorf("going back: %q", got)
	}
}
