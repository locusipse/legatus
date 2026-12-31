package install

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/folders"
)

// A release up to 2027.1.1 keeps no table of Forma's folder, and its Centurion
// cannot read the newer workflows there. Where lgs waits for the older lgs, it
// takes its table out only once that release is installed, so that a hand over
// cut off leaves the newer release with its workflows. A later release writes
// the table itself. A table of the person's stays. Where lgs does not wait, it
// takes the table out only after it has replaced itself, so that no cut leaves
// the newer release whole and without it.
func TestGoingBackTakesOutTheTableOfFormasFolder(t *testing.T) {
	const mine = "\n[workflow_folder.\"mine\"]\npath = \"/srv/flows\"\n"
	home := folders.Label("forma-home")
	for _, c := range []struct {
		name                          string
		from, to                      string
		noDatabase, installs, refused bool
		stays                         bool
	}{
		{name: "the older release is installed", from: "2", to: "1", installs: true},
		{name: "it is not", from: "2", to: "1", stays: true},
		{name: "a release that writes the table itself", from: "2027.3.0", to: "2027.2.0", installs: true, stays: true},
		{name: "no database to put back", from: "2", to: "1", noDatabase: true},
		{name: "no database, and lgs cannot be replaced", from: "2", to: "1", noDatabase: true, refused: true, stays: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A database nothing has recorded a version for is of the older release.
			t.Setenv("FAKE_UNRECORDED", c.to)
			f := newFixture(t)
			f.install(t, c.to, full(c.to))
			if !c.noDatabase {
				f.run(t, 1, "a")
			}
			f.install(t, c.from, full(c.from))
			write(t, f.path("centurion/config.toml"), f.config(t)+mine)
			listed := func() bool {
				_, ok := folders.Get(f.config(t), folders.WorkflowFolder, home)
				return ok
			}
			if !listed() {
				t.Fatal("not listed to begin with")
			}
			if c.refused {
				write(t, f.path("bin/"+Program), "not lgs's")
			}
			in := f.installer(otherLgs(t, c.to))
			var said []string
			stood := false // the table, when lgs had just been replaced
			in.Log = func(format string, args ...any) {
				said = append(said, fmt.Sprintf(format, args...))
				if strings.HasPrefix(format, "replaced lgs") {
					stood = listed()
				}
			}
			res, err := in.Install(t.Context())
			if c.refused {
				if err == nil || errors.Is(err, ErrRestart) {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrRestart) || res.HandBack == c.noDatabase {
				t.Fatal(res, err)
			}
			if c.noDatabase && !c.refused {
				if !stood {
					t.Error("taken out before lgs is replaced")
				}
				if !strings.Contains(strings.Join(said, "\n"), "If this is cut off, run 'lgs update'") {
					t.Error("not said what to do if this is cut off:", said)
				}
			}
			if !c.noDatabase {
				if !listed() {
					t.Error("taken out before the older release is installed")
				}
				if c.installs {
					older := f.installer(releaseDir(t, c.to, full(c.to)))
					older.Restarted, older.DatabaseByCaller = true, true
					if _, err := older.Install(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				if err := in.Settle(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if listed() != c.stays {
				t.Error("listed:", listed())
			}
			if !strings.Contains(f.config(t), mine) {
				t.Error("a table of the person's is gone:\n" + f.config(t))
			}
		})
	}
}
