package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/config"
	"github.com/locusipse/legatus/internal/manifest"
)

// standIns is a home with no install and a PATH that holds only the stand-in
// tools named, each a shell script. With nobody at a terminal.
type standIns struct {
	t          *testing.T
	home, said string
}

func newStandIns(t *testing.T, scripts map[string]string) standIns {
	t.Helper()
	root := t.TempDir()
	s := standIns{t, filepath.Join(root, "legatus"), filepath.Join(root, "said")}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", root)
	t.Setenv("LEGATUS_HOME", s.home)
	t.Setenv("PATH", bin)
	t.Setenv("SAID", s.said)
	s.person("")
	return s
}

// person puts a person at the terminal who types text, or nobody for "". PERSON
// tells the stand-ins, which ask no terminal of their own.
func (s standIns) person(text string) {
	s.t.Setenv("PERSON", text)
	old := terminal
	s.t.Cleanup(func() { terminal = old })
	terminal = func() io.Reader {
		if text == "" {
			return nil
		}
		return strings.NewReader(text)
	}
}

func (s standIns) run(args ...string) (int, string, string) {
	var out, errw bytes.Buffer
	code := Run(context.Background(), args, &out, &errw, "test")
	return code, out.String(), errw.String()
}

// called is what the stand-ins were asked to set.
func (s standIns) called() string {
	data, _ := os.ReadFile(s.said)
	return string(data)
}

// tool is a stand-in that has config: it answers with the listing in the
// contract file, refuses the value "bad", exits 4 for planar's explorer with
// nobody there and records what else it is set to.
func standInTool(t *testing.T, name string) string {
	t.Helper()
	listing, err := filepath.Abs(filepath.Join("..", "..", "testdata", "contract", name+"-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	return `case "$2" in
list) /bin/cat '` + listing + `' ;;
check) echo '{"format":"config.v1","file":"f","problems":[],"unknown":["old"]}' ;;
set) [ "$4" != bad ] || { echo "` + name + `: $3 takes something else; nothing was changed" >&2; exit 1; }
     [ "$3" != explorer ] || [ -n "$PERSON" ] || exit 4
     echo "` + name + ` $3 $4" >> "$SAID" ;;
unset) [ "$3" != explorer ] || [ -n "$PERSON" ] || exit 4
     echo "` + name + ` unset $3" >> "$SAID" ;;
esac
`
}

const tooOld = `echo "unknown command" >&2; exit 2
`

func allTools(t *testing.T) map[string]string {
	return map[string]string{"forma": standInTool(t, "forma"), "planar": standInTool(t, "planar"), "centurion": tooOld}
}

func TestConfigListShowsEveryToolAndWhereEachIsSet(t *testing.T) {
	s := newStandIns(t, allTools(t))
	code, out, errw := s.run("config", "list", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d %q", code, errw)
	}
	var doc configDocument[config.Listing]
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Tools) != 4 || doc.Tools[0].Tool != "lgs" || doc.Tools[0].Document.Settings[0].Source != "default" ||
		doc.Tools[1].Document == nil || doc.Tools[2].Document == nil || !strings.Contains(doc.Tools[3].Unavailable, "no settings to show") {
		t.Errorf("%s", out)
	}
	code, out, _ = s.run("config", "list")
	for _, want := range []string{"build.max_cost", "extract.max_cost", "file HOME/config.toml", "env PLANAR_EXPLORER",
		"centurion: this version has no settings to show here; edit " + filepath.Join(filepath.Dir(s.home), ".centurion", "config.toml")} {
		if code != ExitOK || !strings.Contains(out, want) {
			t.Errorf("exit %d, no %q in:\n%s", code, want, out)
		}
	}
}

func TestConfigNamesAMissingToolAndTheOthersWork(t *testing.T) {
	// planar answers with its help, as a program too old to have config may.
	s := newStandIns(t, map[string]string{"planar": "echo planar\n", "centurion": tooOld})
	code, out, errw := s.run("config", "check")
	if code != ExitOK || !strings.Contains(out, "lgs: the settings are sound") || !strings.Contains(out, "forma: not installed") ||
		!strings.Contains(out, "planar: too old") {
		t.Errorf("exit %d %q %q", code, out, errw)
	}
	if code, _, errw := s.run("config", "set", "forma", "planar", "off"); code != ExitNoTool {
		t.Errorf("missing: exit %d %q", code, errw)
	}
	for _, args := range [][]string{{"set", "centurion", "a", "b"}, {"unset", "centurion", "a"}} {
		code, _, errw := s.run(append([]string{"config"}, args...)...)
		if code != ExitFailed || !strings.Contains(errw, "no settings to change here; nothing was changed; edit ") ||
			strings.Contains(errw, "too old") {
			t.Errorf("%v: exit %d %q", args, code, errw)
		}
	}
}

// Centurion's file is where Centurion reads it: the home the person set, else
// the install's, else Centurion's own.
func TestConfigNamesCenturionsFile(t *testing.T) {
	s := newStandIns(t, map[string]string{"centurion": tooOld})
	named := func(want string) {
		t.Helper()
		code, out, errw := s.run("config", "check", "centurion")
		if line := "centurion: this version has no settings to show here; edit " + want + "\n"; code != ExitOK || out != line {
			t.Errorf("exit %d %q %q, want %q", code, out, errw, line)
		}
	}
	named(filepath.Join(filepath.Dir(s.home), ".centurion", "config.toml"))
	if err := os.MkdirAll(filepath.Join(s.home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.home, "bin", "centurion"), []byte("#!/bin/sh\n"+tooOld), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(s.home, manifest.Manifest{Home: s.home}); err != nil {
		t.Fatal(err)
	}
	named(filepath.Join(s.home, "centurion", "config.toml"))
	theirs := filepath.Join(filepath.Dir(s.home), "theirs")
	t.Setenv("CENTURION_HOME", theirs)
	named(filepath.Join(theirs, "config.toml"))
}

func TestConfigCheckCountsRefusedValues(t *testing.T) {
	for _, c := range []struct{ problems, want string }{
		{`{"name":"a"}`, "1 value is refused"},
		{`{"name":"a"},{"name":"b"}`, "2 values are refused"},
	} {
		s := newStandIns(t, map[string]string{"forma": `echo '{"format":"config.v1","problems":[` + c.problems + `]}'; exit 1` + "\n"})
		if code, _, errw := s.run("config", "check", "forma"); code != ExitFailed || !strings.Contains(errw, c.want) {
			t.Errorf("exit %d %q, want %q", code, errw, c.want)
		}
	}
}

func TestConfigOneBrokenToolLeavesTheOthers(t *testing.T) {
	scripts := allTools(t)
	scripts["forma"] = "echo 'forma: config.toml:1: broken' >&2; exit 1\n"
	s := newStandIns(t, scripts)
	code, out, errw := s.run("config", "list")
	if code != ExitFailed || !strings.Contains(out, "broken") || !strings.Contains(out, "PLANAR_EXPLORER") || !strings.Contains(errw, "forma") {
		t.Errorf("exit %d %q %q", code, out, errw)
	}
}

func TestConfigSetPassesToTheOwner(t *testing.T) {
	s := newStandIns(t, allTools(t))
	if code, _, errw := s.run("config", "set", "forma", "extract.depth", "parts"); code != ExitOK {
		t.Fatalf("exit %d %q", code, errw)
	}
	// What the tool refuses, lgs reports with the tool's words and code.
	if code, _, errw := s.run("config", "set", "forma", "extract.depth", "bad"); code != ExitFailed || !strings.Contains(errw, "takes something else") {
		t.Errorf("refused: exit %d %q", code, errw)
	}
	// With nobody there a widening setting is the tool's to refuse, and lgs
	// names its own command.
	code, _, errw := s.run("config", "set", "planar", "explorer", "/a b/page")
	if code != exitPerson || !strings.Contains(errw, "lgs config set planar explorer '/a b/page'") {
		t.Errorf("widening: exit %d %q", code, errw)
	}
	if got := s.called(); got != "forma extract.depth parts\n" {
		t.Errorf("set %q", got)
	}
	s.person("x")
	if code, _, errw := s.run("config", "set", "planar", "explorer", "/page"); code != ExitOK {
		t.Errorf("a person: exit %d %q", code, errw)
	}
	if !strings.Contains(s.called(), "planar explorer /page") {
		t.Errorf("set %q", s.called())
	}
}

func TestConfigOwnSettings(t *testing.T) {
	s := newStandIns(t, nil)
	file := filepath.Join(s.home, "config.toml")
	if code, _, errw := s.run("config", "set", "lgs", "build.max_cost", "60"); code != ExitFailed || !strings.Contains(errw, "nothing was changed") {
		t.Errorf("refused: exit %d %q", code, errw)
	}
	code, _, errw := s.run("config", "set", "lgs", "build.max_cost", "25")
	if code != exitPerson || !strings.Contains(errw, "lgs config set lgs build.max_cost 25") {
		t.Errorf("nobody: exit %d %q", code, errw)
	}
	s.person("no\n")
	if code, _, _ := s.run("config", "set", "lgs", "build.max_cost", "25"); code != ExitFailed {
		t.Errorf("not agreed: exit %d", code)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a file was written: %v", err)
	}
	if err := os.MkdirAll(s.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("# kept\nother = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.person("yes\n")
	if code, _, errw := s.run("config", "set", "lgs", "build.max_cost", "25"); code != ExitOK {
		t.Fatalf("exit %d %q", code, errw)
	}
	if data, _ := os.ReadFile(file); string(data) != "# kept\nother = 1\n\n[build]\nmax_cost = 25\n" {
		t.Errorf("file %q", data)
	}
	if v, err := configured(config.BuildMaxCost, 10); v != 25 || err != nil {
		t.Errorf("build: %v %v", v, err)
	}
	if v, err := totalCost(nil); v != 20 || err != nil {
		t.Errorf("here: %v %v", v, err)
	}
}

// The tool refuses a bad value of a widening setting and says why, also with
// nobody there; one it would take is the person's to set, with lgs's command.
func TestConfigAToolRefusesBeforeLgsAsksForAPerson(t *testing.T) {
	scripts := allTools(t)
	scripts["planar"] = strings.Replace(scripts["planar"], `echo "planar $3 $4" >> "$SAID"`,
		`echo "planar: only a person; run planar config set" >&2; exit 4`, 1)
	s := newStandIns(t, scripts)
	code, _, errw := s.run("config", "set", "planar", "explorer", "bad")
	if code != ExitFailed || !strings.Contains(errw, "takes something else") {
		t.Errorf("refused: exit %d %q", code, errw)
	}
	for _, person := range []string{"", "x"} {
		s.person(person)
		code, _, errw = s.run("config", "set", "planar", "explorer", "/page")
		if code != exitPerson || !strings.Contains(errw, "lgs config set planar explorer /page") {
			t.Errorf("person %q: exit %d %q", person, code, errw)
		}
	}
}

func TestConfigSetTakesNoValueThatLooksLikeAFlag(t *testing.T) {
	s := newStandIns(t, allTools(t))
	for _, args := range [][]string{{"forma", "extract.max_read", "--", "-h"}, {"forma", "--", "-h", "1"}} {
		code, _, errw := s.run(append([]string{"config", "set"}, args...)...)
		if code == ExitOK || !strings.Contains(errw, "nothing was changed") {
			t.Errorf("%v: exit %d %q", args, code, errw)
		}
	}
	if got := s.called(); got != "" {
		t.Errorf("set %q", got)
	}
}

func TestConfigUnsetPassesToTheOwner(t *testing.T) {
	s := newStandIns(t, allTools(t))
	if code, _, errw := s.run("config", "unset", "forma", "extract.depth"); code != ExitOK {
		t.Fatalf("exit %d %q", code, errw)
	}
	code, _, errw := s.run("config", "unset", "planar", "explorer")
	if code != exitPerson || !strings.Contains(errw, "lgs config unset planar explorer") {
		t.Errorf("widening: exit %d %q", code, errw)
	}
	if code, _, _ := s.run("config", "unset", "forma", "--", "-h"); code == ExitOK {
		t.Errorf("a flag: exit %d", code)
	}
	if got := s.called(); got != "forma unset extract.depth\n" {
		t.Errorf("called %q", got)
	}
}

func TestConfigUnsetOwnSettings(t *testing.T) {
	s := newStandIns(t, nil)
	file := filepath.Join(s.home, "config.toml")
	code, out, errw := s.run("config", "unset", "lgs", "build.max_cost")
	if code != ExitOK || !strings.Contains(out, "is not set") {
		t.Fatalf("not set: exit %d %q %q", code, out, errw)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a file was written: %v", err)
	}
	if err := os.MkdirAll(s.home, 0o700); err != nil {
		t.Fatal(err)
	}
	const set = "# kept\n[build]\nmax_cost = 3 # low\n[here]\nmax_cost = 4\n"
	if err := os.WriteFile(file, []byte(set), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errw = s.run("config", "unset", "lgs", "build.max_cost")
	if code != exitPerson || !strings.Contains(errw, "lgs config unset lgs build.max_cost") {
		t.Errorf("nobody: exit %d %q", code, errw)
	}
	s.person("yes\n")
	code, out, errw = s.run("config", "unset", "lgs", "build.max_cost")
	if code != ExitOK || !strings.Contains(errw, "with any comment on it?") || !strings.Contains(out, "max_cost = 3 # low") {
		t.Fatalf("exit %d %q %q", code, out, errw)
	}
	if data, _ := os.ReadFile(file); string(data) != "# kept\n[build]\n[here]\nmax_cost = 4\n" {
		t.Errorf("file %q", data)
	}
}
