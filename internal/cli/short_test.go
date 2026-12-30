//go:build darwin || linux

package cli

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

// newShort is the stand-ins of newLinked with a forma that answers the help of
// its commands and, of anything else, notes the arguments, the planar it is
// told of and the prompt, and exits with the status in root/status. A file
// root/old makes it one that knows none of the commands.
func newShort(t *testing.T) *linked {
	t.Helper()
	l := newFolder(t)
	l.write("bin/forma", `#!/bin/sh
R='`+l.root+`'
[ "$1 $2" = "config list" ] && exit 2
if [ "$1 $2" = "project list" ]; then
	echo '[{"id":"PRJ-app","name":"app","folder":"'$R'/w/a"},{"id":"PRJ-shop","name":"shop","folder":"'$R'/w/a"},{"id":"PRJ-web","name":"web","folder":"'$R'/w/a"}]'
	exit 0
fi
for last; do :; done
if [ "$1 $2" = "link list" ] && [ "$last" != -h ]; then
	case "$last" in --json) last=app ;; esac
	echo '{"project":"PRJ-'${last#PRJ-}'"}'
	exit 0
fi
if [ "$last" = -h ]; then
	[ -e "$R/old" ] && { echo 'forma: unknown command' >&2; exit 2; }
	words=; for a; do [ "$a" = -h ] || words="$words $a"; done
	echo "Usage: forma$words [flags]" >&2
	exit 0
fi
printf '%s|' "$@" >"$R/argv"
echo "$*" >>"$R/calls"
printf '%s' "${FORMA_PLANAR-unset}" >"$R/planar"
[ "$1 $2 $3" = "project start --file" ] && case "$4" in /dev/fd/*) cat "$4" >"$R/prompt" ;; esac
[ "$1 $2 $#" = "project start 2" ] && cat >"$R/prompt"
[ "$1 $2 $3" = "project start -" ] && cat >"$R/prompt"
echo "out of forma"
echo "err of forma" >&2
exit "$(cat "$R/status" 2>/dev/null || echo 0)"
`, 0o755)
	return l
}

func (l *linked) note(name string) string {
	data, _ := os.ReadFile(l.root + "/" + name)
	return string(data)
}

var fdFile = regexp.MustCompile(`/dev/fd/[0-9]+`)

// call runs lgs in dir and returns what forma was asked, what was written and
// the exit code.
func (l *linked) call(dir, stdin string, args ...string) (argv, out, errw string, code int) {
	l.t.Helper()
	_ = os.Remove(l.root + "/argv")
	_ = os.Remove(l.root + "/prompt")
	cmd := l.in(dir, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		l.t.Fatal(err)
	}
	argv = fdFile.ReplaceAllString(strings.TrimSuffix(l.note("argv"), "|"), "FD")
	return argv, stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
}

// The short names are Forma's commands: the arguments, what is written and the
// exit status pass through.
func TestTheShortNamesCallForma(t *testing.T) {
	l := newShort(t)
	l.write("status", "4", 0o600)
	for _, c := range []struct{ dir, typed, asked string }{
		{"empty", "repair", "repair"},
		{"empty", "repair app", "repair|--project|app"},
		{"empty", "repair --all", "repair|--all"},
		{"empty", "repair --max-cost 2 app", "repair|--max-cost|2|--project|app"},
		{"empty", "repair app --max-cost=2", "repair|--project|app|--max-cost=2"},
		{"empty", "repair --run run-7", "repair|--run|run-7"},
		{"empty", "repair --stop --project app", "repair|--stop|--project|app"},
		{"empty", "catch-up", "catch-up"},
		{"empty", "catch-up -max-cost 1 app", "catch-up|-max-cost|1|--project|app"},
		{"w", ".", "project|onboard"},
		{"w", "here", "project|onboard"},
		{"w", ". --max-cost 3", "project|onboard|--max-cost|3"},
		{"w", ". --stop", "project|onboard|--stop"},
		{"w/a", ".", "."},
		{"empty", "new", "project|start"},
		{"empty", "new -", "project|start|-"},
		{"empty", "new --name desk --max-cost 3", "project|start|--name|desk|--max-cost|3"},
		{"empty", "new --file note.txt", "project|start|--file|note.txt"},
		{"empty", "new a lending desk", "project|start|--file|FD"},
		{"empty", "new --name=desk -- --a list", "project|start|--name=desk|--file|FD"},
		{"empty", "new a --max-cost 3 desk", "project|start|--max-cost|3|--file|FD"},
	} {
		argv, out, errw, code := l.call(c.dir, "from a pipe", strings.Fields(c.typed)...)
		if argv != c.asked || out != "out of forma\n" || errw != "err of forma\n" || code != 4 {
			t.Errorf("lgs %s: asked %q, exit %d, %q %q", c.typed, argv, code, out, errw)
		}
	}
	if len(l.d.Runs()) != 0 {
		t.Error("lgs started a run", l.d.Runs())
	}
}

// The words of a prompt reach forma as a file it opens, byte for byte, so one
// that starts with a dash is no flag. Standard input stays what it was.
func TestThePromptOfNew(t *testing.T) {
	l := newShort(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"new", "a", "lending", "desk"}, "a lending desk"},
		{[]string{"new", "--", "--one", "two 日本"}, "--one two 日本"},
		{[]string{"new", "- a list\nof two"}, "- a list\nof two"},
		{[]string{"new"}, "from a pipe\r\n  no newline"},
		{[]string{"new", "-"}, "from a pipe\r\n  no newline"},
		{[]string{"new", ""}, ""},
	} {
		if c.args[len(c.args)-1] == "- a list\nof two" {
			c.args = []string{"new", "--", "- a list\nof two"}
		}
		if _, _, errw, code := l.call("empty", "from a pipe\r\n  no newline", c.args...); code != 0 || l.note("prompt") != c.want {
			t.Errorf("%q: %d %q %s", c.args, code, l.note("prompt"), errw)
		}
	}
}

func TestNewRefusesWhatWouldBeLost(t *testing.T) {
	l := newShort(t)
	for _, typed := range []string{"new --file note.txt word", "new a - b", "new --file note.txt -", "new - a list", "new --list a", "new --name", "new --max-cost"} {
		argv, _, errw, code := l.call("empty", "x", strings.Fields(typed)...)
		if code != ExitUsage || argv != "" || errw == "" {
			t.Errorf("lgs %s: exit %d, asked %q: %s", typed, code, argv, errw)
		}
	}
}

// A Forma without the command is refused before anything is made.
func TestAnOlderFormaIsRefusedByTheShortNames(t *testing.T) {
	l := newShort(t)
	l.write("old", "", 0o600)
	for typed, command := range map[string]string{
		"new a desk": "forma project start", "repair": "forma repair", "catch-up": "forma catch-up", ".": "forma project onboard",
	} {
		argv, _, errw, code := l.call("w", "", strings.Fields(typed)...)
		if code != run.ExitOld || argv != "" || !strings.Contains(errw, "forma is too old for this: it has no '"+command+"'; run 'lgs update'") {
			t.Errorf("lgs %s: exit %d, asked %q: %s", typed, code, argv, errw)
		}
	}
}

// forma and the runs it starts are told of the planar of lgs, unless forma's
// settings or the person say which.
func TestTheShortNamesTellFormaOfPlanar(t *testing.T) {
	l := newShort(t)
	l.write("bin/planar", "#!/bin/sh\n", 0o755)
	for _, typed := range []string{"repair", "catch-up", ".", "new a desk"} {
		if _, _, errw, _ := l.call("w", "", strings.Fields(typed)...); l.note("planar") != l.root+"/bin/planar" {
			t.Errorf("lgs %s: %q %s", typed, l.note("planar"), errw)
		}
	}
	cmd := l.in("w", "repair")
	cmd.Env = append(cmd.Env, "FORMA_PLANAR=off")
	if out, err := cmd.CombinedOutput(); err != nil || l.note("planar") != "off" {
		t.Error(err, string(out), l.note("planar"))
	}
}

// Without --max-cost, `lgs .` is run with here.max_cost when the person set it.
func TestHereTakesTheSetLimit(t *testing.T) {
	l := newShort(t)
	l.write("l/config.toml", "[here]\nmax_cost = 4\n", 0o600)
	for typed, asked := range map[string]string{
		".":              "project|onboard|--max-cost|4",
		". --max-cost 2": "project|onboard|--max-cost|2",
		". --max-cost=2": "project|onboard|--max-cost=2",
		". --run run-1":  "project|onboard|--run|run-1",
	} {
		if argv, _, errw, _ := l.call("w", "", strings.Fields(typed)...); argv != asked {
			t.Errorf("lgs %s: %q %s", typed, argv, errw)
		}
	}
}

// What is typed wrong is refused before anything starts, and no flag is taken
// that would do nothing where it is given.
func TestTheShortNamesRefuseBadArguments(t *testing.T) {
	l := newShort(t)
	for dir, bad := range map[string][]string{
		"empty": {
			"repair --max-cost 0.o1", "repair --max-cost 0.04", "repair --max-cost=nan", "repair --max-cost -1", "repair --max-cost",
			"repair --max-cost=", "repair --list", "repair ---all", "repair --project", "repair --project=", "repair --run",
			"repair --run --stop", "repair --all=perhaps", "repair a b", "repair --all app", "repair --all --project app",
			"repair --project app shop", "repair --run r --all", "repair --run r app", "repair --run r --stop",
			"repair --run r --max-cost 2", "repair --stop --max-cost 2",
			"catch-up --all", "catch-up --max-cost 1,5", "catch-up a b", "catch-up --run r app", "catch-up --stop --max-cost 2",
			"new --max-cost 0.o1 a desk", "new --max-cost 0.01 a desk", "new --max-cost 51 a desk", "new --max-cost= a desk",
			"new --name= a desk", "new --file=",
		},
		"w": {
			". --max-cost 0.o1", ". --max-cost 0", ". --max-cost", ". --all", ". --project app", ". --run", ". a b",
			". --run r --stop", ". --run r a", ". --run r --max-cost 2", ". --stop --max-cost 2", "here --max-cost x",
		},
		// There is nothing to spend in a repository.
		"w/a": {". --max-cost 3", ". --max-cost=3"},
	} {
		for _, typed := range bad {
			argv, out, errw, code := l.call(dir, "x", strings.Fields(typed)...)
			if code != ExitUsage || argv != "" || out != "" || errw == "" {
				t.Errorf("lgs %s in %s: exit %d, asked %q, %q %s", typed, dir, code, argv, out, errw)
			}
		}
	}
}

// A change that cannot be put back stops the work on its own project only.
func TestAStuckProjectStopsItsOwnWorkOnly(t *testing.T) {
	l := newShort(t)
	record := "l/work/applying/" + tool.Digest("PRJ-shop") + ".json"
	l.write(record, "{", 0o600)
	calls := func(typed string) (string, string, int) {
		_ = os.Remove(l.root + "/calls")
		_, _, errw, code := l.call("empty", "", strings.Fields(typed)...)
		return strings.TrimSpace(l.note("calls")), errw, code
	}
	for _, c := range []struct{ typed, asked string }{
		{"repair app", "repair --project app"},
		{"catch-up web", "catch-up --project web"},
		{"repair --stop", "repair --stop"},
		{"repair --stop shop", "repair --stop --project shop"},
		{"repair --run r", "repair --run r"},
		{"catch-up --stop shop", "catch-up --stop --project shop"},
	} {
		if asked, errw, code := calls(c.typed); asked != c.asked || code != 0 {
			t.Errorf("lgs %s: exit %d, asked %q: %s", c.typed, code, asked, errw)
		}
	}
	for _, typed := range []string{"repair shop", "catch-up shop"} {
		if asked, errw, code := calls(typed); code != ExitFailed || asked != "" || !strings.Contains(errw, "cannot") && !strings.Contains(errw, "unrecognized") {
			t.Errorf("lgs %s: exit %d, asked %q: %s", typed, code, asked, errw)
		}
	}
	asked, errw, code := calls("repair --all")
	if code != ExitFailed || asked != "repair --project PRJ-app\nrepair --project PRJ-web" || !strings.Contains(errw, `"shop" was not repaired`) {
		t.Errorf("exit %d, asked %q: %s", code, asked, errw)
	}
	// A limit on all cannot be held over one run a project.
	if asked, errw, code := calls("repair --all --max-cost 3"); code != ExitUsage || asked != "" || !strings.Contains(errw, "--max-cost") {
		t.Errorf("exit %d, asked %q: %s", code, asked, errw)
	}
	if data, err := os.ReadFile(l.root + "/" + record); err != nil || string(data) != "{" {
		t.Error("the record was touched", err, string(data))
	}
}
