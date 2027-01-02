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

// checkAnswered is an answer of the check: folders' workflows, the database's
// and the folders that were not read, each as Centurion writes it.
func checkAnswered(workflows, installed, unread string) string {
	return `{"format":"centurion.workflow-check.v1","asks":false,"workflows":[` + workflows + `],"unread":[` + unread +
		`],"installed":{"state":"read","asks":false,"say":[],"workflows":[` + installed + `]}}`
}

// answering has the next Centurion answer a check with workflows, of which
// those of the database are installed.
func (f fixture) answering(t *testing.T, workflows, installed string) {
	t.Helper()
	write(t, f.path("centurion/check.json"), checkAnswered(workflows, installed, ""))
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
	stopping = `{"name":"mine/nightly","version":3,"folder":"/srv/flows/nightly","asks":true,"say":["mine/nightly@3 in /srv/flows/nightly: x@1 is gone"]}`
	// A notice is printed and asks nothing.
	notice      = `{"name":"mine/old","version":1,"folder":"/srv/flows/old","asks":false,"say":["mine/old@1 in /srv/flows/old: y@1 goes in 9.0"]}`
	stoppingToo = `{"name":"mine/nightly","version":2,"asks":true,"say":["mine/nightly@2 installed: x@1 is gone; waiting: R-7 (waiting)"],
		"waiting_runs":[{"run":"R-7","status":"waiting"}]}`
	ownWaits = `{"name":"legatus/build","version":1,"asks":true,"say":["legatus/build@1 installed: x@1 is gone"],
		"waiting_runs":[{"run":"R-9","status":"waiting"}]}`
)

func TestAnUpdateAsksWhenCenturionSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		says   []string
	}{
		"a workflow, in a folder and installed": {checkAnswered(stopping, stoppingToo, ""), []string{
			"for you to decide", "mine/nightly@3 in /srv/flows/nightly: x@1 is gone", "mine/nightly@2 installed: x@1 is gone; waiting: R-7 (waiting)"}},
		"a folder that was not read": {checkAnswered("", "", `{"folder":"/srv/gone","asks":true,"say":["/srv/gone: it is not there"]}`), []string{"/srv/gone: it is not there"}},
		"a database that was not read": {`{"format":"centurion.workflow-check.v1","asks":true,"workflows":[],"unread":[],"installed":{"state":"not_checked","why":"w","asks":true,"say":["the installed workflows: a newer program used it"],"workflows":[]}}`,
			[]string{"a newer program used it"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			write(t, f.path("centurion/check.json"), c.answer)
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
			if _, err := f.update(t, func(in *Installer) { in.Ask = func(context.Context, string) bool { return false } }); !errors.Is(err, ErrNotGoneOn) || strings.Contains(err.Error(), "--go-on") {
				t.Fatal(err)
			}
			if _, err := f.update(t, func(in *Installer) { in.Ask = func(context.Context, string) bool { return true } }); err != nil {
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

// Notices are printed. What the update replaces, by its folder or as installed,
// is no reason to ask; runs that wait on it are named.
func TestAnUpdateGoesOnWhereNothingOfThePersonsAsks(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	shipped := `{"name":"legatus/build","version":1,"folder":"` + folders.Path(f.home, "legatus") + `/build","asks":true,"say":["the set's folder"]}`
	f.answering(t, shipped+","+notice, ownWaits)
	// Centurion exits 1 where a workflow stops, also one broken before.
	t.Setenv("FAKE_CHECK_EXIT", "1")
	said, err := f.update(t, func(in *Installer) {
		in.Ask = func(context.Context, string) bool { t.Error("asked"); return false }
	})
	if err != nil {
		t.Fatal(err, said)
	}
	for _, want := range []string{"legatus/build@1, which Centurion's check flags without saying whether these runs go on: R-9 (waiting)",
		"mine/old@1 in /srv/flows/old: y@1 goes in 9.0"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	if strings.Contains(said, "for you to decide") || strings.Contains(said, "the set's folder") || strings.Contains(said, "x@1 is gone") {
		t.Error(said)
	}
}

func TestACheckThatCannotBeMadeIsNotFine(t *testing.T) {
	for name, set := range map[string]func(*testing.T, fixture){
		"a Centurion without the check": func(t *testing.T, _ fixture) { t.Setenv("FAKE_OLD_CENTURION", "1") },
		"an answer of another form":     func(t *testing.T, f fixture) { write(t, f.path("centurion/check.json"), `{"format":"else"}`) },
		"an answer without asks": func(t *testing.T, f fixture) {
			write(t, f.path("centurion/check.json"), checkAnswered(`{"name":"a","version":1,"folder":"/x","verdict":"fine","findings":[]}`, "", ""))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			set(t, f)
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "hat would stop working is not known") {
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
	update := func() (string, error) {
		in := f.installer(releaseDir(t, "2", real("2")))
		*f.said = nil
		_, err := in.Install(t.Context())
		said := strings.Join(*f.said, "\n")
		t.Log(said)
		if strings.Contains(said, "could not check") || !strings.Contains(said, "mine/old@4 ") {
			t.Fatal(err, said)
		}
		return said, err
	}
	// Without a database nothing says which Centurion was used last: asked.
	if said, err := update(); !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "for you to decide") {
		t.Fatal(err, said)
	}
	// Once this Centurion has used the database, what was so before asks nothing,
	// and is said.
	cmd := exec.Command(built, "--daemon", "never", "bundle", "install", filepath.Join(person, "assess"))
	cmd.Env = append(os.Environ(), "CENTURION_HOME="+f.path("centurion"))
	installed, _ := cmd.CombinedOutput()
	t.Log(string(installed))
	if said, err := update(); err != nil || !strings.Contains(said, "to know") || !strings.Contains(said, "assess@4 (installed): ") {
		t.Fatal(err, said)
	}
}

// Whatever is not a clear and whole answer is a check that could not be made.
func TestAnAnswerThatDoesNotSayFineIsNotFine(t *testing.T) {
	const head = `{"format":"centurion.workflow-check.v1","asks":false,"workflows":[`
	const installed = `"installed":{"state":"read","asks":false,"say":[],"workflows":[]}}`
	whole := checkAnswered("", "", "")
	one := func(rest string) string {
		return checkAnswered(`{"name":"mine/a","version":1,"folder":"/x",`+rest+`}`, "", "")
	}
	for name, c := range map[string]struct {
		answer string
		env    string
	}{
		"no workflows":            {answer: `{"format":"centurion.workflow-check.v1","unread":[],` + installed},
		"no unread":               {answer: head + `],` + installed},
		"no installed":            {answer: head + `],"unread":[]}`},
		"no installed workflows":  {answer: head + `],"unread":[],"installed":{"state":"read","asks":false,"say":[]}}`},
		"installed without asks":  {answer: head + `],"unread":[],"installed":{"state":"read","say":[],"workflows":[]}}`},
		"a workflow without asks": {answer: one(`"say":[]`)},
		"a workflow without say":  {answer: one(`"asks":false`)},
		"a say that is null":      {answer: one(`"asks":false,"say":null`)},
		"asks that is no bool":    {answer: one(`"asks":"no","say":[]`)},
		"a folder without asks":   {answer: checkAnswered("", "", `{"folder":"/y","why":"w"}`)},
		"another exit":            {answer: whole, env: "FAKE_CHECK_EXIT=2"},
		// The top says what the items say, or something is missing from them.
		"no top asks":                  {answer: strings.Replace(whole, `"asks":false,"workflows"`, `"workflows"`, 1)},
		"a top that no item bears out": {answer: strings.Replace(whole, `"asks":false,"workflows"`, `"asks":true,"workflows"`, 1)},
		"killed":                       {answer: whole, env: "FAKE_CHECK_KILLED=1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			write(t, f.path("centurion/check.json"), c.answer)
			if k, v, ok := strings.Cut(c.env, "="); ok {
				t.Setenv(k, v)
			}
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, "could not check") {
				t.Fatal(err, said)
			}
		})
	}
}

// A workflow in the database is the set's by what lgs recorded of what it
// installed, not by its name.
func TestAPersonsWorkflowWithTheSetsPrefixIsNamed(t *testing.T) {
	stops := func(name, digest string) string {
		return `{"name":"` + name + `","version":1,"digest":"` + digest + `","asks":true,"say":["` + name + `@1 installed: x@1 is gone"]}`
	}
	ours := strings.Repeat("a", 64)
	for name, c := range map[string]struct {
		workflow string
		asks     bool
		says     string
	}{
		"a name the set has not":        {stops("legatus/mine", ""), true, "legatus/mine@1 installed"},
		"the set's, by its record":      {stops("legatus/build", ours), false, ""},
		"the set's name, another files": {stops("legatus/build", strings.Repeat("b", 64)), true, "legatus/build@1 installed"},
		// Installed before digests were stored: taken by its name, and said.
		"the set's name, no digest": {stops("legatus/build", ""), false, "taken for lgs's own by name"},
		"another tool's prefix":     {stops("forma/mine", ""), true, "forma/mine@1 installed"},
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

// Nothing is written before the yes: what a person changed in Forma's folder is
// still there after a no.
func TestANoLeavesFormasFolderAsItIs(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", full("1"))
	edited := f.path("forma/workflows/extract/main.lua")
	write(t, edited, "-- mine\n")
	f.answering(t, stopping, "")
	in := f.installer(releaseDir(t, "2", full("2")))
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrNotGoneOn) {
		t.Fatal(err)
	}
	if got := read(t, edited); got != "-- mine\n" {
		t.Errorf("written again: %q", got)
	}
}

// What is in Forma's folder is Forma's only by a name Forma's have, and only
// when the folder can be read. Anything else is the person's.
func TestWhatIsFormasInItsFolder(t *testing.T) {
	for name, c := range map[string]struct {
		workflow string
		unread   bool
		asks     bool
	}{
		"one of Forma's":        {"forma/extract", false, false},
		"one Forma's starts":    {"forma/extract-draft", false, false},
		"one the person added":  {"forma/mine", false, true},
		"a folder that is gone": {"forma/extract", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", full("1"))
			folder := f.path("forma/workflows")
			if c.unread {
				if err := os.Remove(filepath.Join(folder, "workflows.json")); err != nil {
					t.Fatal(err)
				}
			}
			of := filepath.Join(folder, strings.TrimPrefix(c.workflow, "forma/"))
			if err := os.MkdirAll(of, 0o755); err != nil {
				t.Fatal(err)
			}
			f.answering(t, `{"name":"`+c.workflow+`","version":1,"folder":"`+of+`","asks":true,"say":["`+c.workflow+`: x@1 is gone"]}`, "")
			in := f.installer(releaseDir(t, "2", full("2")))
			*f.said = nil
			_, err := in.Install(t.Context())
			said := strings.Join(*f.said, "\n")
			if errors.Is(err, ErrNotGoneOn) != c.asks || c.asks != strings.Contains(said, c.workflow+": x@1 is gone") {
				t.Fatal(err, said)
			}
		})
	}
}

// A question is never put without a reason, and a line that is cut says so.
func TestWhatIsSaidOfAQuestion(t *testing.T) {
	for name, c := range map[string]struct{ say, want string }{
		"no line":       {`[]`, "mine/a@1: Centurion gave no reason"},
		"an empty line": {`[""]`, "mine/a@1: Centurion gave no reason"},
		"a long line":   {`["` + strings.Repeat("a", 5000) + `"]`, "aaa [cut]"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			f.answering(t, `{"name":"mine/a","version":1,"folder":"/x","asks":true,"say":`+c.say+`}`, "")
			said, err := f.update(t, func(*Installer) {})
			if !errors.Is(err, ErrNotGoneOn) || !strings.Contains(said, c.want) {
				t.Fatal(err, said)
			}
		})
	}
}

// What going back means is said before the person is asked.
func TestGoingBackIsExplainedBeforeTheQuestion(t *testing.T) {
	f := twoReleases(t)
	f.answering(t, stopping, "")
	asked := ""
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	in.Ask = func(context.Context, string) bool {
		asked = strings.Join(*f.said, "\n")
		return false
	}
	*f.said = nil
	if _, err := in.Install(t.Context()); !errors.Is(err, ErrNotGoneOn) {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "backed up on 2026-01-02T03:04:05Z") || !strings.Contains(asked, "is open again") {
		t.Fatal(asked)
	}
}

// Stopped after the new programs were put in place and before the manifest said
// so: a no does not say that nothing was changed, and names both ways out.
func TestANoAfterAStopInTheSwitch(t *testing.T) {
	for _, out := range []string{"finish", "go back"} {
		t.Run(out, func(t *testing.T) {
			f := newFixture(t)
			f.install(t, "1", fake.Standard("1"))
			f.kill(t, releaseDir(t, "2", fake.Standard("2")), "launchers")
			f.answering(t, stopping, "")
			for _, ask := range []func(context.Context, string) bool{nil, func(context.Context, string) bool { return false }} {
				_, err := f.update(t, func(in *Installer) { in.Ask = ask })
				if !errors.Is(err, ErrNotGoneOn) || strings.Contains(err.Error(), "nothing was changed") {
					t.Fatal(err)
				}
				for _, want := range []string{"programs are already in place", "--go-on", "lgs update --release 1"} {
					if !strings.Contains(err.Error(), want) {
						t.Error(want, "is not said:", err)
					}
				}
			}
			rel := "1"
			if out == "finish" {
				rel = "2"
				if _, err := f.update(t, func(in *Installer) { in.GoOn = true }); err != nil {
					t.Fatal(err)
				}
			} else {
				f.install(t, "1", fake.Standard("1"))
			}
			if got, err := os.Readlink(f.path("current")); err != nil || got != filepath.Join("versions", rel) {
				t.Error(got, err)
			}
			if m, _ := manifest.Read(f.home); m.Release != rel {
				t.Error(m.Release)
			}
		})
	}
}
