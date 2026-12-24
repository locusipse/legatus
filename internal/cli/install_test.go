package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// installed is a home with release 1 of the fake tools, from a folder. The
// release's lgts is the test binary, so no run replaces itself.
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
	lgts(t, "install", "--from-dir", release)
	return filepath.Join(user, ".legatus"), release
}

// lgts runs a command that must succeed and returns all it says.
func lgts(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if code := Run(context.Background(), args, &out, &out, "test"); code != ExitOK {
		t.Fatalf("lgts %v: exit %d\n%s", args, code, out.String())
	}
	return out.String()
}

func TestInstallAgainUsesTheRecordedSource(t *testing.T) {
	home, _ := installed(t)
	program := filepath.Join(home, "versions", "1", "forma", "bin", "forma")
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	lgts(t, "install")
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
	lgts(t, "check") // works without its source
}

func TestASettingThatLeadsElsewhereIsNamed(t *testing.T) {
	home, release := installed(t)
	t.Setenv("CENTURION_HOME", filepath.Join(home, "centurion"))
	if out := lgts(t, "check"); strings.Contains(out, "CENTURION_HOME is set") {
		t.Fatal(out)
	}
	t.Setenv("CENTURION_HOME", t.TempDir())
	for _, args := range [][]string{{"install", "--from-dir", release}, {"check"}, {"ps"}} {
		if out := lgts(t, args...); !strings.Contains(out, "CENTURION_HOME is set to "+os.Getenv("CENTURION_HOME")) {
			t.Errorf("lgts %v did not name the setting:\n%s", args, out)
		}
	}
}
