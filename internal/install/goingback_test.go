package install

import (
	"errors"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/folders"
)

// The lgs gone back to may not know the table of Forma's folder, and its
// Centurion cannot read the newer workflows there: lgs takes its table out
// before it hands over, and a hand over that installs nothing puts it back. A
// table of the person's stays.
func TestGoingBackTakesOutTheTableOfFormasFolder(t *testing.T) {
	const mine = "\n[workflow_folder.\"mine\"]\npath = \"/srv/flows\"\n"
	home := folders.Label("forma-home")
	for _, c := range []struct {
		name            string
		noDatabase      bool
		installs, stays bool
	}{
		{name: "the older release is installed", installs: true},
		{name: "it is not", stays: true},
		{name: "no database to put back", noDatabase: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", full("1"))
			if !c.noDatabase {
				f.run(t, 1, "a")
			}
			f.install(t, "2", full("2"))
			write(t, f.path("centurion/config.toml"), f.config(t)+mine)
			listed := func() bool {
				_, ok := folders.Get(f.config(t), folders.WorkflowFolder, home)
				return ok
			}
			if !listed() {
				t.Fatal("not listed to begin with")
			}
			in := f.installer(otherLgs(t, "1"))
			res, err := in.Install(t.Context())
			if !errors.Is(err, ErrRestart) || res.HandBack == c.noDatabase {
				t.Fatal(res, err)
			}
			if listed() {
				t.Error("the older lgs finds the table")
			}
			if !c.noDatabase {
				if c.installs {
					older := f.installer(releaseDir(t, "1", schema("1", 1)))
					older.Restarted, older.DatabaseByCaller = true, true
					if _, err := older.Install(t.Context()); err != nil {
						t.Fatal(err)
					}
					// Stands for an lgs that knows no such table, and so writes none.
					text, err := folders.Remove(f.config(t), folders.WorkflowFolder, home)
					if err != nil {
						t.Fatal(err)
					}
					write(t, f.path("centurion/config.toml"), text)
				}
				if err := in.Settle(t.Context()); err != nil {
					t.Fatal(err)
				}
				if listed() != c.stays {
					t.Error("listed:", listed())
				}
			}
			if !strings.Contains(f.config(t), mine) {
				t.Error("a table of the person's is gone:\n" + f.config(t))
			}
		})
	}
}
