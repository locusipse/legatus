package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakedaemon"
	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/migrate"
)

// installed is a home with release 1 of the fake tools, from a folder. The
// release's lgs is the test binary, so no run replaces itself.
func installed(t *testing.T) (home, release string) {
	t.Helper()
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("PATH", t.TempDir())
	// Nothing here may reach GitHub.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	for _, v := range []string{"LEGATUS_HOME", "LEGATUS_REPO", "GH_TOKEN", "GITHUB_TOKEN",
		"FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE"} {
		t.Setenv(v, "")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	release = fake.Write(t, t.TempDir(), "1", platform, fake.Standard("1"), program)
	lgs(t, "install", "--from-dir", release)
	return filepath.Join(user, ".legatus"), release
}

// lgs runs a command that must succeed and returns all it says.
func lgs(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if code := Run(context.Background(), args, &out, &out, "test"); code != ExitOK {
		t.Fatalf("lgs %v: exit %d\n%s", args, code, out.String())
	}
	return out.String()
}

func TestInstallAgainUsesTheRecordedSource(t *testing.T) {
	home, _ := installed(t)
	program := filepath.Join(home, "versions", "1", "forma", "bin", "forma")
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	lgs(t, "install")
	if _, err := os.Stat(program); err != nil {
		t.Fatal(err)
	}
}

func TestTheSourceCanBeChanged(t *testing.T) {
	_, release := installed(t)
	src, _, err := source(t.Context(), "", "dir:"+release)
	if err != nil || src.String() != "dir:"+release {
		t.Fatal(src, err)
	}
	t.Setenv("LEGATUS_REPO", "someone/releases")
	src, repo, err := source(t.Context(), "", "dir:"+release)
	if err != nil || src.String() != "github:someone/releases" || repo != "someone/releases" {
		t.Fatal(src, repo, err)
	}
	if src, _, err = source(t.Context(), release, "github:a/b"); err != nil || src.String() != "dir:"+release {
		t.Fatal(src, err)
	}
}

func TestAMissingReleaseFolderIsExplained(t *testing.T) {
	_, release := installed(t)
	if err := os.RemoveAll(release); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"install", "update"} {
		var out bytes.Buffer
		code := Run(context.Background(), []string{name}, &out, &out, "test")
		if code != ExitFailed || !strings.Contains(out.String(), "LEGATUS_REPO=locusipse/legatus") {
			t.Errorf("%s: exit %d\n%s", name, code, out.String())
		}
	}
	lgs(t, "check") // works without its source
}

func TestASettingThatLeadsElsewhereIsNamed(t *testing.T) {
	home, release := installed(t)
	t.Setenv("CENTURION_HOME", filepath.Join(home, "centurion"))
	if out := lgs(t, "check"); strings.Contains(out, "CENTURION_HOME is set") {
		t.Fatal(out)
	}
	t.Setenv("CENTURION_HOME", t.TempDir())
	for _, args := range [][]string{{"install", "--from-dir", release}, {"check"}, {"ps"}} {
		if out := lgs(t, args...); !strings.Contains(out, "CENTURION_HOME is set to "+os.Getenv("CENTURION_HOME")) {
			t.Errorf("lgs %v did not name the setting:\n%s", args, out)
		}
	}
}

// An update leaves a daemon of the earlier release running: it says to stop it,
// and stops nothing.
func TestAnUpdateOverARunningDaemonSaysToStopIt(t *testing.T) {
	installed(t)
	short, err := os.MkdirTemp("/tmp", "lgu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	t.Setenv("CENTURION_DATABASE", filepath.Join(short, "c.db"))
	d := fakedaemon.New(t, filepath.Join(short, "c.db.sock"))
	for _, command := range []string{"install", "update"} {
		d.Server("centurion 0")
		if out := lgs(t, command); !strings.Contains(out, "lgs stop centurion") {
			t.Error(command, out)
		}
		d.Server("centurion 1")
		if out := lgs(t, command); strings.Contains(out, "lgs stop centurion") {
			t.Error(command, out)
		}
	}
}

// An update that would stop a workflow of the person's is not made with nobody
// at a terminal, until --go-on says so.
func TestAnUpdateThatStopsAWorkflowNeedsGoOn(t *testing.T) {
	home, release := installed(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	fake.Write(t, release, "2", platform, fake.Standard("2"), program)
	answer := `{"format":"centurion.workflow-check.v1","asks":true,"workflows":[{"name":"mine/nightly","version":1,"folder":"/srv/nightly",` +
		`"asks":true,"say":["mine/nightly@1 in /srv/nightly: x@1 is gone"]}],"unread":[],"installed":{"state":"no_database","asks":false,"say":[],"workflows":[]}}`
	if err := os.WriteFile(filepath.Join(home, "centurion", "check.json"), []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := Run(context.Background(), []string{"update"}, &out, &out, "test")
	if code != ExitFailed || !strings.Contains(out.String(), "mine/nightly@1 in /srv/nightly: x@1 is gone") || !strings.Contains(out.String(), "--go-on") {
		t.Fatal(code, out.String())
	}
	if said := lgs(t, "update", "--go-on"); !strings.Contains(said, "x@1 is gone") || !strings.Contains(said, "release 2") {
		t.Fatal(said)
	}
}

// At a terminal the person is asked, and a no changes nothing.
func TestAnUpdateAsksAtATerminal(t *testing.T) {
	built := filepath.Join(t.TempDir(), "lgs")
	if out, err := exec.Command("go", "build", "-o", built, "../../cmd/lgs").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	program, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("TERM", "xterm")
	for _, v := range []string{"LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE"} {
		t.Setenv(v, "")
	}
	release := fake.Write(t, t.TempDir(), "1", platform, fake.Standard("1"), program)
	if out, err := exec.Command(built, "install", "--from-dir", release).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	home := filepath.Join(user, ".legatus")
	fake.Write(t, release, "2", platform, fake.Standard("2"), program)
	answer := `{"format":"centurion.workflow-check.v1","asks":true,"workflows":[],"unread":[{"folder":"/srv/gone","asks":true,"say":["/srv/gone: it is not there"]}],"installed":{"state":"no_database","asks":false,"say":[],"workflows":[]}}`
	if err := os.WriteFile(filepath.Join(home, "centurion", "check.json"), []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		answer  string
		code    int
		release string
	}{{"n\r", ExitFailed, "1"}, {"\x03", ExitFailed, "1"}, {"Y\r", ExitOK, "2"}} {
		term := faketerm.Start(t, exec.Command(filepath.Join(home, "bin", "lgs"), "update"))
		term.Wait("go on all the same?")
		term.Send(c.answer)
		if code := term.Exit(); code != c.code {
			t.Fatal(c.answer, code, term.Text())
		}
		m, err := manifest.Read(home)
		if err != nil || m.Release != c.release {
			t.Fatal(c.answer, err, m.Release, term.Text())
		}
	}
}

// After an update that replaced only lgs, check has not looked at everything: it
// does not call the install sound. Nothing it looked at is broken, so it exits
// as it does after any update that failed.
func TestCheckOfAnUnfinishedUpdateIsNotSound(t *testing.T) {
	home, _ := installed(t)
	program := filepath.Join(home, "bin", "lgs")
	if err := os.WriteFile(program, []byte("another lgs"), 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(home)
	if err != nil {
		t.Fatal(err)
	}
	m.ProgramSHA256 = fake.Sum([]byte("another lgs"))
	if err := manifest.Write(home, m); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := Run(context.Background(), []string{"check"}, &out, &out, "test")
	said := out.String()
	if code != ExitOK || strings.Contains(said, "the install is sound") || strings.Contains(said, "broken") {
		t.Fatal(code, said)
	}
	for _, want := range []string{"what could be checked is in order", "were not checked", "'lgs update'"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
}

// A record of the move that cannot be parsed stops no command: it is said once,
// and check does not call the setup sound.
func TestARecordOfTheMoveThatCannotBeReadStopsNothing(t *testing.T) {
	home, _ := installed(t)
	record := filepath.Join(home, migrate.RecordName)
	if err := os.WriteFile(record, []byte("{not a record"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(os.Getenv("HOME"), ".centurion", "data")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"update", "check", "uninstall"} {
		var out bytes.Buffer
		code := Run(context.Background(), []string{command}, &out, &out, "test")
		want, said := ExitOK, 1
		switch command {
		case "check":
			want = ExitFailed
		case "uninstall":
			said = 0
		}
		if code != want || strings.Count(out.String(), record) != said {
			t.Errorf("%s: exit %d\n%s", command, code, out.String())
		}
	}
}
