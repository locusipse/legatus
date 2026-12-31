package install

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func killAt(t *testing.T, step string, f func() error) {
	t.Helper()
	old := reached
	reached = func(s string) error {
		if s == step {
			return errKilled
		}
		return nil
	}
	err := f()
	reached = old
	if !errors.Is(err, errKilled) {
		t.Fatal(err)
	}
}

func twoReleases(t *testing.T) fixture {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "b")
	return f
}

func (f fixture) everywhere(t *testing.T) string {
	out := "live: " + runs(t, f.path(engine))
	return out + " | before: " + strings.Join(f.backups(t, backedUpKind), ",") + " | aside: " + strings.Join(f.backups(t, asideKind), ",")
}

// kill during going back, then work goes on with release 2, then any install.
func TestWorkDoneAfterAKillIsKept(t *testing.T) {
	for _, step := range []string{"manifest", "restoring"} {
		t.Run(step, func(t *testing.T) {
			f := twoReleases(t)
			killAt(t, step, func() error { return f.to(t, "1", schema("1", 1)) })
			database(t, f.path(engine), "INSERT INTO runs VALUES('LATER')")
			f.install(t, "2", schema("2", 2))
			got := f.everywhere(t)
			t.Log(got, "\n", strings.Join(*f.said, "\n"))
			if !strings.Contains(got, "LATER") {
				t.Error("the run made after the kill is lost")
			}
		})
	}
}

// The newer Centurion is used between going back's copy and the switch.
func TestWorkOfTheNewerBeforeTheOlderInstallsIsSetAside(t *testing.T) {
	f := twoReleases(t)
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	write(t, in.Self, "another lgs")
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
	f.run(t, 2, "x") // release 2's centurion, still the installed one
	older := f.installer(releaseDir(t, "1", schema("1", 1)))
	older.Restarted = true
	_, err := older.Install(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.has(t, "a")
	if got := f.backups(t, asideKind); !slices.Contains(got, "2: a b x") {
		t.Errorf("set aside: %q", got)
	}
}

// Going back handed over, and the older lgs cannot install: what then?
func TestAHandOverThatStopsChangesNoDatabase(t *testing.T) {
	f := twoReleases(t)
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	write(t, in.Self, "another lgs")
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
	*f.said = nil
	write(t, in.Self, program)
	f.install(t, "2", schema("2", 2)) // the person stays on 2
	f.has(t, "a b")
}

// A person's approval of a workflow whose name starts with lgs-.
func TestAPersonsGrantWithOurPrefixStays(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	p := f.path("centurion/config.toml")
	mine := "\n[grant_program.\"lgs-tools/build make\"]\npath = \"/usr/bin/make\"\nworkflow = \"lgs-tools/build@1\"\ndigest = \"" + strings.Repeat("a", 64) + "\"\n"
	write(t, p, f.config(t)+mine)
	f.install(t, "1", schema("1", 1))
	if !strings.Contains(f.config(t), "lgs-tools/build") {
		t.Error("a repeated install removed the person's approval")
	}
}
