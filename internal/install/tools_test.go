package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/manifest"
)

// answering has the next Centurion answer a check with workflows, of which
// those of the database are installed.
func (f fixture) answering(t *testing.T, workflows, installed string) {
	t.Helper()
	write(t, f.path("centurion/check.json"), `{"format":"centurion.workflow-check.v1","workflows":[`+workflows+
		`],"unread":[],"installed":{"state":"read","workflows":[`+installed+`]}}`)
}

// update moves f from release 1 to release 2, with lgs replaced already.
func (f fixture) update(t *testing.T, set func(*Installer)) (string, error) {
	t.Helper()
	in := f.installer(releaseDir(t, "2", fake.Standard("2")))
	set(in)
	*f.said = nil
	_, err := in.Install(t.Context())
	return strings.Join(*f.said, "\n"), err
}

const (
	stopping = `{"name":"mine/nightly","version":3,"folder":"/srv/flows/nightly","verdict":"must_change",
		"findings":[{"finding":"must_change","tool":"x@1","stops":true,"what":"x@1 is gone"}]}`
	untold = `{"name":"mine/made","version":1,"folder":"/srv/flows/made","verdict":"cannot_tell",
		"findings":[{"finding":"cannot_tell","tool":"","what":"a name is made at run time"}]}`
	later = `{"name":"mine/old","version":1,"folder":"/srv/flows/old","verdict":"must_change",
		"findings":[{"finding":"must_change","tool":"y@1","before":"9.0","what":"y@1 goes in 9.0"}]}`
	stoppingWaits = `{"name":"mine/nightly","version":2,"verdict":"must_change",
		"findings":[{"finding":"must_change","tool":"x@1","stops":true,"what":"x@1 is gone"}],
		"waiting_runs":[{"run":"R-7","status":"waiting"}]}`
	ownWaits = `{"name":"legatus/build","version":1,"verdict":"must_change",
		"findings":[{"finding":"must_change","tool":"x@1","stops":true,"what":"x@1 is gone"}],
		"waiting_runs":[{"run":"R-9","status":"waiting"}]}`
)

func TestAnUpdateAsksBeforeWorkflowsOfThePersonsStop(t *testing.T) {
	for name, c := range map[string]struct {
		workflows, installed string
		says                 []string
	}{
		"one that stops, and the run that waits on it": {stopping, stoppingWaits, []string{
			"would stop working", "mine/nightly@3 in /srv/flows/nightly: x@1 is gone", "mine/nightly@2 (installed): x@1 is gone; runs that wait on it: R-7 (waiting)"}},
		"one that could not be checked": {untold, "", []string{"could not be checked", "mine/made@1 in /srv/flows/made: a name is made at run time"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			f.answering(t, c.workflows, c.installed)
			before := f.snapshot(t)
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(err.Error(), "--go-on") {
				t.Fatal(err)
			}
			for _, want := range c.says {
				if !strings.Contains(said, want) {
					t.Error(want, "is not said:\n"+said)
				}
			}
			f.unchanged(t, before)
			// A person who says no is not told of the flag, and one who says yes
			// goes on, as does --go-on.
			if _, err := f.update(t, func(in *Installer) { in.Ask = func(context.Context) bool { return false } }); !errors.Is(err, ErrNotGoneOn) || strings.Contains(err.Error(), "--go-on") {
				t.Fatal(err)
			}
			if _, err := f.update(t, func(in *Installer) { in.Ask = func(context.Context) bool { return true } }); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("--go-on", func(t *testing.T) {
		f := newFixture(t)
		f.install(t, "1", fake.Standard("1"))
		f.answering(t, stopping, "")
		said, err := f.update(t, func(in *Installer) { in.GoOn = true })
		if m, _ := manifest.Read(f.home); err != nil || m.Release != "2" || !strings.Contains(said, "x@1 is gone") {
			t.Fatal(err, m.Release, said)
		}
	})
}

func TestAnUpdateGoesOnWhereNothingOfThePersonsStops(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	// What the set ships, by its folder or its name, is replaced by the update.
	shipped := `{"name":"legatus/build","version":1,"folder":"` + folders.Path(f.home, "legatus") + `/build","verdict":"must_change",
		"findings":[{"finding":"must_change","tool":"x@1","stops":true,"what":"x@1 is gone"}]}`
	f.answering(t, shipped+","+later, ownWaits)
	said, err := f.update(t, func(*Installer) {})
	if err != nil {
		t.Fatal(err, said)
	}
	for _, want := range []string{"R-9 (waiting): waits on the old form of legatus/build@1, which would not go on as it is (x@1 is gone)",
		"mine/old@1 in /srv/flows/old: y@1 goes in 9.0 (before 9.0)"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	if strings.Contains(said, "would stop working") {
		t.Error(said)
	}
}

func TestACheckThatCannotBeMadeIsNotFine(t *testing.T) {
	for name, set := range map[string]func(*testing.T, fixture){
		"a Centurion without the check": func(t *testing.T, _ fixture) { t.Setenv("FAKE_OLD_CENTURION", "1") },
		"an answer of another form":     func(t *testing.T, f fixture) { write(t, f.path("centurion/check.json"), `{"format":"else"}`) },
		"a database that was not read": func(t *testing.T, f fixture) {
			write(t, f.path("centurion/check.json"), `{"format":"centurion.workflow-check.v1","workflows":[],"unread":[],"installed":{"state":"not_checked","why":"a newer program used it"}}`)
		},
		"a folder that was not read": func(t *testing.T, f fixture) {
			write(t, f.path("centurion/check.json"), `{"format":"centurion.workflow-check.v1","workflows":[],"unread":[{"folder":"/srv/gone","why":"it is not there"}],"installed":{"state":"no_database"}}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			set(t, f)
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "not") {
				t.Fatal(err, said)
			}
		})
	}
}

// An lgs from before the check has put this one in bin/ before it is asked. A
// no puts the old one back, which the tools that stayed go with.
func TestANoAfterAnOlderLgsPutsItBack(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	f.answering(t, stopping, "")
	dir := fake.Write(t, t.TempDir(), "2", plat, fake.Standard("2"), []byte("program v2"))
	write(t, f.path("bin/lgs"), "program v2")
	m, _ := manifest.Read(f.home)
	m.ProgramSHA256 = fake.Sum([]byte("program v2"))
	if err := manifest.Write(f.home, m); err != nil {
		t.Fatal(err)
	}
	write(t, f.self, "program v2")
	in := f.installer(dir)
	in.Restarted = true
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrNotGoneOn) {
		t.Fatal(err)
	}
	if read(t, f.path("bin/lgs")) != program {
		t.Error("bin/lgs is not the installed release's")
	}
	// Asked before the restart: not again.
	write(t, f.self, program)
	in = f.installer(dir)
	in.Checked = "2"
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
}

// The answers of a built Centurion are read as they are.
func TestTheCheckOfABuiltCenturion(t *testing.T) {
	built := os.Getenv("LGS_E2E_CENTURION_CHECK")
	if built == "" {
		t.Skip("set LGS_E2E_CENTURION_CHECK to a built Centurion with `workflow check --installed`")
	}
	real := func(rel string) fake.Components {
		c := fake.Standard(rel)
		c["centurion"]["bin/centurion"] = "#!/bin/sh\ncase \"${1:-}\" in --version|version) echo 'centurion " + rel + "'; exit 0 ;; esac\nexec '" + built + "' \"$@\"\n"
		return c
	}
	f := newFixture(t)
	f.install(t, "1", real("1"))
	// A workflow of the person's whose child is not there.
	person := t.TempDir()
	write(t, filepath.Join(person, "workflows.json"), `{"schema_version":1,"prefix":"mine"}`)
	for _, name := range []string{"bundle.json", "main.lua"} {
		write(t, filepath.Join(person, "assess", name), read(t, filepath.Join("../../workflows/assess", name)))
	}
	write(t, f.path("centurion/config.toml"), "[workflow_folder.\"user\"]\npath = \""+person+"\"\n")
	// And one that lists a child of Centurion's that is gone.
	for _, name := range []string{"bundle.json", "main.lua"} {
		text := read(t, filepath.Join("../../workflows/assess", name))
		text = strings.Replace(text, `"name": "assess"`, `"name": "old"`, 1)
		text = strings.Replace(text, `"legatus/assess-draft@3"`, `"centurion-agent-call@1"`, 1)
		write(t, filepath.Join(person, "old", name), text)
	}
	// So that there is a database to read.
	cmd := exec.Command(built, "--daemon", "never", "bundle", "install", filepath.Join(person, "assess"))
	cmd.Env = append(os.Environ(), "CENTURION_HOME="+f.path("centurion"))
	installed, _ := cmd.CombinedOutput()
	in := f.installer(releaseDir(t, "2", real("2")))
	*f.said = nil
	_, err := in.Install(t.Context())
	said := strings.Join(*f.said, "\n")
	t.Log(string(installed), said)
	if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "assess@4 (installed): ") || !strings.Contains(said, "mine/old@4 in ") || strings.Contains(said, "could not check the installed") {
		t.Fatal(err, said)
	}
}

// Whatever is not a clear and whole answer is a check that could not be made.
func TestAnAnswerThatDoesNotSayFineIsNotFine(t *testing.T) {
	const head = `{"format":"centurion.workflow-check.v1","workflows":[`
	const tail = `],"unread":[],"installed":{"state":"read","workflows":[]}}`
	one := func(rest string) string {
		return head + `{"name":"mine/a","version":1,"folder":"/x",` + rest + `}` + tail
	}
	for name, c := range map[string]struct {
		answer string
		env    string
	}{
		"no workflows":            {answer: `{"format":"centurion.workflow-check.v1","unread":[],"installed":{"state":"read","workflows":[]}}`},
		"no unread":               {answer: `{"format":"centurion.workflow-check.v1","workflows":[],"installed":{"state":"read","workflows":[]}}`},
		"no installed workflows":  {answer: `{"format":"centurion.workflow-check.v1","workflows":[],"unread":[],"installed":{"state":"read"}}`},
		"an unknown state":        {answer: `{"format":"centurion.workflow-check.v1","workflows":[],"unread":[],"installed":{"state":"half","workflows":[]}}`},
		"a failed exit":           {answer: head + tail, env: "FAKE_CHECK_EXIT=1"},
		"another exit":            {answer: one(`"verdict":"must_change","findings":[{"finding":"must_change","before":"9.0","what":"w"}]`), env: "FAKE_CHECK_EXIT=2"},
		"killed":                  {answer: head + tail, env: "FAKE_CHECK_KILLED=1"},
		"must change, no finding": {answer: one(`"verdict":"must_change","findings":[]`)},
		"cannot tell, no finding": {answer: one(`"verdict":"cannot_tell","findings":[]`)},
		"no verdict":              {answer: one(`"findings":[]`)},
		"an unknown verdict":      {answer: one(`"verdict":"refused","findings":[]`)},
		"an unknown finding":      {answer: one(`"verdict":"fine","findings":[{"finding":"new_kind","what":"w"}]`)},
		"announced without when":  {answer: one(`"verdict":"must_change","findings":[{"finding":"must_change","what":"w"}]`)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			write(t, f.path("centurion/check.json"), c.answer)
			if k, v, ok := strings.Cut(c.env, "="); ok {
				t.Setenv(k, v)
			}
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "could not be checked") && !strings.Contains(said, "could not check") {
				t.Fatal(err, said)
			}
		})
	}
}

// A workflow in the database is the set's by what lgs recorded of what it
// installed, not by its name.
func TestAPersonsWorkflowWithTheSetsPrefixIsNamed(t *testing.T) {
	stops := func(name, digest string) string {
		return `{"name":"` + name + `","version":1,"digest":"` + digest + `","verdict":"must_change",
			"findings":[{"finding":"must_change","stops":true,"what":"x@1 is gone"}]}`
	}
	ours := strings.Repeat("a", 64)
	for name, c := range map[string]struct {
		workflow string
		asks     bool
		says     string
	}{
		"a name the set has not":        {stops("legatus/mine", ""), true, "legatus/mine@1 (installed)"},
		"the set's, by its record":      {stops("legatus/build", ours), false, ""},
		"the set's name, another files": {stops("legatus/build", strings.Repeat("b", 64)), true, "legatus/build@1 (installed)"},
		// Installed before digests were stored: taken by its name, and said.
		"the set's name, no digest": {stops("legatus/build", ""), false, "taken for lgs's own by name"},
		"another tool's prefix":     {stops("forma/mine", ""), true, "forma/mine@1 (installed)"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", full("1"))
			text := f.config(t)
			text += "\n[grant_folder.\"lgs-1 legatus/build folder\"]\npath = \"/w\"\nworkflow = \"legatus/build@1\"\ndigest = \"" + ours + "\"\n"
			write(t, f.path("centurion/config.toml"), text)
			f.answering(t, "", c.workflow)
			in := f.installer(releaseDir(t, "2", full("2")))
			*f.said = nil
			_, err := in.Install(t.Context())
			said := strings.Join(*f.said, "\n")
			if errors.Is(err, ErrNotGoneOn) != c.asks || !c.asks && err != nil || !strings.Contains(said, c.says) {
				t.Fatal(err, said)
			}
		})
	}
}

// An install over the database an uninstall kept is checked like an update.
func TestAnInstallOverAKeptDatabaseIsChecked(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", fake.Standard("1"))
	f.run(t, 1, "a")
	if err := f.installer("").Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.answering(t, "", stopping)
	said, err := f.update(t, func(*Installer) {})
	if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "x@1 is gone") {
		t.Fatal(err, said)
	}
}
