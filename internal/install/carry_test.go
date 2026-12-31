package install

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/folders"
)

// carried is what each `centurion grant carry` of the fake was given: the
// digests of its two folders, in the order of the calls, "from" then "to".
func (f fixture) carried(t *testing.T) []map[string]string {
	t.Helper()
	data, err := os.ReadFile(f.path("centurion/carried"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		_, answer, _ := strings.Cut(line, " ")
		found, err := folders.Digests([]byte(answer))
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		of := map[string]string{}
		for name, d := range found {
			of[name] = d.Digest
		}
		out = append(out, of)
	}
	return out
}

// An update has Centurion carry a person's approvals over, from the workflows
// of the release before to those of this one, Legatus's and Forma's. Going
// back does the same with the two exchanged, and a repeated install nothing.
func TestAnUpdateCarriesApprovalsOver(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	if got := f.carried(t); got != nil {
		t.Fatalf("a first install carried %v", got)
	}
	one := f.grantsOf(t)
	f.install(t, "2", full("2"))
	two := f.grantsOf(t)
	digest := func(m map[string]folders.Grant, rel, name string) string { return m[rel+" "+name+" folder"].Digest }
	check := func(got []map[string]string, from, to map[string]folders.Grant, a, b string) {
		t.Helper()
		if len(got) != 4 {
			t.Fatalf("%d folders: %v", len(got), got)
		}
		for i, name := range []string{"legatus/build", "forma/extract"} {
			if got[2*i][name] != digest(from, a, name) || got[2*i+1][name] != digest(to, b, name) || got[2*i][name] == got[2*i+1][name] {
				t.Errorf("%s: from %s to %s, not %s to %s", name, got[2*i][name], got[2*i+1][name], digest(from, a, name), digest(to, b, name))
			}
		}
	}
	check(f.carried(t), one, two, "1", "2")
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "added folder legatus/build work: /a/path/of/yours for legatus/build@1") {
		t.Error(said)
	}
	if err := os.Remove(f.path("centurion/carried")); err != nil {
		t.Fatal(err)
	}
	f.install(t, "2", full("2"))
	if got := f.carried(t); got != nil {
		t.Errorf("a repeated install carried %v", got)
	}
	f.install(t, "1", full("1"))
	check(f.carried(t), two, f.grantsOf(t), "2", "1")
}

// What cannot be carried over is said, and the update stands: it is asked again.
func TestAnUpdateGoesOnWhenNothingCanBeCarried(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	t.Setenv("FAKE_NO_CARRY", "1")
	f.install(t, "2", full("2"))
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "could not carry your approvals over") || !strings.Contains(said, "carry refused") {
		t.Error(said)
	}
	if got := f.grantsOf(t); len(got) != 32 {
		t.Errorf("%q", labels(got))
	}
}

// What Centurion says it did not carry reaches the person, though it succeeds.
func TestWhatIsNotCarriedIsSaid(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	const left = "legatus/build@1 -> legatus/build@2: it starts a workflow that its folder does not hold"
	t.Setenv("FAKE_NOT_CARRIED", left)
	const problem = "/a/workflow/broken: manifest is not JSON"
	t.Setenv("FAKE_PROBLEM", problem)
	*f.said = nil
	f.install(t, "2", full("2"))
	if !slices.Contains(*f.said, "not carried: "+left) || !slices.Contains(*f.said, "warning: "+problem) {
		t.Errorf("%q", *f.said)
	}
}

// A release whose Centurion keeps no approvals has none to carry: its
// workflows are not read for it, and nothing is said.
func TestNothingIsCarriedFromACenturionWithoutApprovals(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	t.Setenv("FAKE_OLD_CENTURION", "1")
	*f.said = nil
	// It cannot check the workflows either, which the person goes on past.
	in := f.installer(releaseDir(t, "2", full("2")))
	in.GoOn = true
	if _, err := in.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.carried(t); got != nil {
		t.Errorf("carried %v", got)
	}
	if said := strings.Join(*f.said, "\n"); strings.Contains(said, "approv") {
		t.Error(said)
	}
}

// A probe that fails says nothing of which Centurion it is: the carry is tried,
// and what it cannot do is said.
func TestAProbeThatFailsDoesNotDropTheApprovals(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	t.Setenv("FAKE_BROKEN_HELP", "1")
	f.install(t, "2", full("2"))
	if got := f.carried(t); len(got) != 4 {
		t.Errorf("%d folders: %v", len(got), got)
	}
	t.Setenv("FAKE_NO_CARRY", "1")
	*f.said = nil
	f.install(t, "1", full("1"))
	if said := strings.Join(*f.said, "\n"); !strings.Contains(said, "could not carry your approvals over") {
		t.Error(said)
	}
}
