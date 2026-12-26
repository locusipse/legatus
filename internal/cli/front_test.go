//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakedaemon"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/manifest"
)

// newFront is newLinked as an install: its launchers are the stand-ins, and
// forma's and planar's screens say what they were given and wait for a line.
func newFront(t *testing.T) *linked {
	t.Helper()
	l := newLinked(t)
	l.link("latest", "current", 0)
	for _, name := range []string{"forma", "centurion", "centuriond"} {
		data, err := os.ReadFile(l.root + "/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "forma" {
			// While root/killed is there, forma's screen leaves the terminal
			// raw and is killed.
			data = []byte("#!/bin/sh\n" + `if [ "$1 $2" = "project open" ]; then
	if [ -f '` + l.root + `/killed' ]; then stty raw -echo; printf '\033[?1049h\033[?25l'; echo FORMA-DIES; kill -KILL $$; fi
	echo "FORMA-SCREEN $3"; read line; exit 0
fi
` + strings.TrimPrefix(string(data), "#!/bin/sh\n"))
		}
		l.write("l/bin/"+name, string(data), 0o755)
	}
	l.write("l/bin/planar", "#!/bin/sh\n[ \"$*\" = 'map -h' ] && exit 0\necho PLANAR-MAP; read line\n", 0o755)
	if err := manifest.Write(l.root+"/l", manifest.Manifest{Home: l.root + "/l", Release: "1"}); err != nil {
		t.Fatal(err)
	}
	// With a manifest the daemon is that of CENTURION_HOME, as before.
	l.write("c/data/centurion.db", "", 0o644)
	return l
}

// seen waits for text written after the first from bytes, and returns where
// the output then ends.
func seen(t *testing.T, term *faketerm.Terminal, from int, text string) int {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if all := term.Text(); len(all) > from && strings.Contains(all[from:], text) {
			return len(all)
		}
	}
	t.Fatalf("the terminal never showed %q:\n%s", text, term.Text()[from:])
	return 0
}

// opened waits for a project on the first section. On a busy machine the list
// can come after the screen stopped waiting for it, and then r shows it.
func opened(t *testing.T, term *faketerm.Terminal, project string) int {
	t.Helper()
	from := 0
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		all := term.Text()
		if strings.Contains(all, project) {
			return len(all)
		}
		if strings.Contains(all[from:], "r reads again") || strings.Contains(all[from:], "r shows them") {
			from = len(all)
			term.Send("r")
		}
	}
	t.Fatalf("the screen never showed %s:\n%s", project, term.Text())
	return 0
}

func TestTheScreenOpensTheOtherScreensAndComesBack(t *testing.T) {
	l := newFront(t)
	l.d.Make("r1", "", "legatus/repair", `{"projects":["PRJ-shop"]}`, time.Now())
	l.d.Open("r1", fakedaemon.Gate{ID: "g1", Kind: "approval", Prompt: "Require place_order instead."})
	l.d.Script(nil, func(run string, _ fakedaemon.Answer) { l.d.End(run, "completed", `{"summary":"1 link repaired."}`) })

	term := faketerm.Start(t, l.command())
	at := opened(t, term, `"shop"`)

	// The project of the directory is none here, so the first is app.
	term.Send("o")
	at = seen(t, term, at, "FORMA-SCREEN PRJ-app")
	term.Send("\n")
	at = seen(t, term, at, `"shop"`)

	term.Send("m")
	at = seen(t, term, at, "PLANAR-MAP")
	term.Send("\n")
	at = seen(t, term, at, `"shop"`)

	term.Send("\t")
	at = seen(t, term, at, "legatus repair")
	term.Send("o")
	at = seen(t, term, at, "place_order")
	decide(term, true, "")
	at = seen(t, term, at, "Press Enter to return to the screen.")
	term.Send("\r")
	seen(t, term, at, "Nothing is under way.")
	term.Send("q")
	if code := term.Exit(); code != ExitOK {
		t.Fatal(code, term.Text())
	}
	if got := l.d.Answers(); len(got) != 1 || got[0].Decision != "approve" {
		t.Error(got)
	}
}

// A program that fails, is stopped with Ctrl-C or is killed leaves the screen
// and the terminal as they were.
func TestTheScreenSurvivesWhatItRan(t *testing.T) {
	l := newFront(t)
	l.write("killed", "", 0o644)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The shell that waits reports the terminal's mode once lgs has ended.
	cmd := exec.Command("/bin/sh", "-c", `"$0"; echo "EXIT $?"; stty -a`, self)
	cmd.Env = l.command().Env

	term := faketerm.Start(t, cmd)
	at := opened(t, term, `"shop"`)
	term.Send("o")
	from := at
	at = seen(t, term, at, "Press Enter")
	if !strings.Contains(term.Text()[from:], "it was ended by a signal") {
		t.Error(term.Text()[from:])
	}
	term.Send("\r")
	at = seen(t, term, at, `"shop"`)

	if err := os.Remove(l.root + "/killed"); err != nil {
		t.Fatal(err)
	}
	term.Send("o")
	at = seen(t, term, at, "FORMA-SCREEN")
	term.Send("\x03")
	at = seen(t, term, at, `"shop"`)

	l.write("l/bin/planar", "#!/bin/sh\n[ \"$*\" = 'map -h' ] && exit 0\necho 'planar: broken' >&2; exit 1\n", 0o755)
	term.Send("m")
	at = seen(t, term, at, "it ended with exit code 1")
	term.Send("\r")
	at = seen(t, term, at, `"shop"`)
	term.Send("q")
	term.Exit()
	end := term.Text()[at:]
	if !strings.Contains(end, "EXIT 0") || strings.Contains(end, "-icanon") || strings.Contains(end, "-echo ") {
		t.Error(end)
	}
}

func TestAloneWithoutATerminalOrAnInstall(t *testing.T) {
	l := newFront(t)
	help, err := l.command("--help").Output()
	if err != nil {
		t.Fatal(err)
	}
	alone, err := l.command().Output()
	if exit(err) != ExitOK || string(alone) != string(help) {
		t.Errorf("exit %d\n%s", exit(err), alone)
	}

	// On a terminal with no install, one line says how to install.
	if err := os.Remove(l.root + "/l/manifest.json"); err != nil {
		t.Fatal(err)
	}
	term := faketerm.Start(t, l.command())
	if code := term.Exit(); code != ExitFailed {
		t.Error(code)
	}
	said := strings.TrimSpace(term.Text())
	if strings.Contains(said, "\n") || !strings.Contains(said, "lgs install") || strings.Contains(term.Text(), "\x1b") {
		t.Errorf("%q", said)
	}
}

// Ctrl-C at the prompt after a program is Enter.
func TestCtrlCAtThePromptReturnsToTheScreen(t *testing.T) {
	l := newFront(t)
	l.write("l/bin/planar", "#!/bin/sh\n[ \"$*\" = 'map -h' ] && exit 0\nexit 1\n", 0o755)
	term := faketerm.Start(t, l.command())
	at := opened(t, term, `"shop"`)
	term.Send("m")
	at = seen(t, term, at, "Press Enter to return to the screen.")
	term.Send("\x03")
	seen(t, term, at, `"shop"`)
	// Nothing is left reading the terminal: the next key is the screen's.
	term.Send("q")
	if code := term.Exit(); code != ExitOK {
		t.Fatal(code, term.Text())
	}
}

// Asked to stop while another program has the terminal, lgs leaves the
// keyboard as it found it.
func TestStoppedDuringAHandoverTheKeyboardIsRestored(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		l := newFront(t)
		term := faketerm.Start(t, l.command())
		at := opened(t, term, `"shop"`)
		term.Send("m")
		at = seen(t, term, at, "PLANAR-MAP")
		if err := term.Signal(sig); err != nil {
			t.Fatal(err)
		}
		term.Exit()
		all := term.Raw()
		on, off := strings.LastIndex(all, "\x1b[>4;2m"), strings.LastIndex(all, "\x1b[>4m")
		if on < 0 || on > off {
			t.Errorf("%v: modifyOtherKeys stays on after %d: %q", sig, at, all[max(0, len(all)-200):])
		}
	}
}

// A forma that does not answer holds the opening for a few seconds, and then
// the other sections and the map work.
func TestTheScreenOpensWhileFormaHangs(t *testing.T) {
	l := newFront(t)
	l.write("l/bin/forma", "#!/bin/sh\nexec sleep 100\n", 0o755)
	start := time.Now()
	term := faketerm.Start(t, l.command())
	at := seen(t, term, 0, "Still reading the projects")
	if took := time.Since(start); took > 10*time.Second {
		t.Error("opened after", took)
	}
	term.Send("\t")
	at = seen(t, term, at, "Nothing is under way.")
	term.Send("m")
	at = seen(t, term, at, "PLANAR-MAP")
	term.Send("\n")
	seen(t, term, at, "Nothing is under way.")
	start = time.Now()
	term.Send("q")
	if code := term.Exit(); code != ExitOK {
		t.Fatal(code, term.Text())
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Error("left after", took)
	}
}

// A list that becomes slow shows what it showed before and says that it is old
// where the person looks: with more projects than rows, the line above the list
// is out of sight.
func TestAnOldListOfProjectsSaysSo(t *testing.T) {
	l := newFront(t)
	list := func(name string) {
		var projects []string
		for i := range 200 {
			projects = append(projects, fmt.Sprintf(`{"id":"PRJ-%d","name":"p%d","folder":"/f/%d"}`, i, i, i))
		}
		projects = append(projects, fmt.Sprintf(`{"id":"PRJ-last","name":%q,"folder":"/f/last"}`, name))
		l.write("list.json", "["+strings.Join(projects, ",")+"]", 0o644)
	}
	list("LAST")
	l.write("l/bin/forma", "#!/bin/sh\n[ -f '"+l.root+"/held' ] && while [ -f '"+l.root+"/held' ]; do sleep 0.1; done\n"+
		"exec cat '"+l.root+"/list.json'\n", 0o755)
	term := faketerm.Start(t, l.command())
	at := opened(t, term, `"p0"`)
	term.Send("\x1b[F")
	at = seen(t, term, at, `LAST"`)
	l.write("held", "", 0o644)
	list("renamed")
	term.Send("r")
	at = seen(t, term, at, "may be old")
	if err := os.Remove(l.root + "/held"); err != nil {
		t.Fatal(err)
	}
	term.Send("r")
	seen(t, term, at, `"renamed"`)
	term.Send("q")
	term.Exit()
}

// Hundreds of projects and runs open and move without a wait to be seen.
func TestTheScreenWithHundreds(t *testing.T) {
	l := newFront(t)
	var projects []string
	for i := range 500 {
		projects = append(projects, fmt.Sprintf(`{"id":"PRJ-%d","name":"project-%d","folder":"/f/%d"}`, i, i, i))
		l.d.Make(fmt.Sprintf("r%d", i), "", "forma/extract", fmt.Sprintf(`{"project":"PRJ-%d"}`, i), time.Now())
	}
	l.write("list.json", "["+strings.Join(projects, ",")+"]", 0o644)
	l.write("l/bin/forma", "#!/bin/sh\n[ \"$1 $2\" = 'project list' ] && exec cat '"+l.root+"/list.json'\nexit 2\n", 0o755)

	start := time.Now()
	term := faketerm.Start(t, l.command())
	at := opened(t, term, `"project-0"`)
	t.Logf("opened with 500 projects in %v", time.Since(start))
	for _, step := range []struct{ keys, shows, what string }{
		// A row is redrawn only where it differs from what was there.
		{"\x1b[F", `499"`, "to the last project"},
		{"\t", "forma extract", "to 500 runs"},
		{"\x1b[F", "r0", "to the last run"},
	} {
		term.Send(step.keys)
		start = time.Now() // Send pauses before it types
		at = seen(t, term, at, step.shows)
		took := time.Since(start)
		t.Logf("%s in %v", step.what, took)
		if took > 3*time.Second {
			t.Error(step.what, took)
		}
	}
	term.Send("q")
	term.Exit()
}
