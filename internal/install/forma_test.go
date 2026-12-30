package install

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/folders"
)

// lists the folder that forma writes into, as the table of lgs.
func (f fixture) formaFolder(t *testing.T) (string, bool) {
	t.Helper()
	return folders.Get(f.config(t), folders.WorkflowFolder, "lgs-forma-home")
}

// The folder forma writes is listed in an entry of its own, which check does
// not mind, and which uninstall removes.
func TestTheFolderFormaWritesIsListed(t *testing.T) {
	f := newFixture(t)
	with := releaseDir(t, "1", full("1"))
	if _, err := f.installer(with).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.formaFolder(t); !ok || got != f.path("forma/workflows") {
		t.Errorf("%q %v\n%s", got, ok, f.config(t))
	}
	if got := f.problems(t, with); got != "" {
		t.Error(got)
	}
	if err := f.installer("").Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.formaFolder(t); ok {
		t.Errorf("uninstall left %q", got)
	}
}

// A person who lists the folder keeps their table, and lgs adds none.
func TestAPersonsTableForFormasFolderStaysTheOnlyOne(t *testing.T) {
	f := newFixture(t)
	mine := "\n[workflow_folder.forma]\npath = \"" + f.path("forma/workflows") + "\"\n"
	write(t, f.path("centurion/config.toml"), theirs+mine)
	f.install(t, "1", full("1"))
	if _, ok := f.formaFolder(t); ok {
		t.Errorf("listed twice:\n%s", f.config(t))
	}
	if err := f.installer("").Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.config(t), mine) {
		t.Errorf("the person's table is gone:\n%s", f.config(t))
	}
}

// A workflow is allowed what it names only in the bytes forma says it wrote.
func TestAFormaWorkflowIsAllowedOnlyAsFormaWroteIt(t *testing.T) {
	for name, c := range map[string]struct {
		env, value, says string
		allowed          []string
	}{
		"changed after": {"FAKE_WRONG_SUM", "extract", "extract is not allowed anything", []string{"forma/catch-up", "forma/intake", "forma/onboard", "forma/queue", "forma/repair"}},
		"no checksums":  {"FAKE_NO_FILES", "1", "does not give the checksums", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			t.Setenv(c.env, c.value)
			f.install(t, "1", full("1"))
			want := wanted("1", append(slices.Clone(legatusNames), c.allowed...)...)
			if got := labels(f.grantsOf(t)); !slices.Equal(got, want) {
				t.Errorf("%q", got)
			}
			if said := strings.Join(*f.said, "\n"); strings.Count(said, c.says) != 1 {
				t.Errorf("%q is not said once:\n%s", c.says, said)
			}
		})
	}
}
