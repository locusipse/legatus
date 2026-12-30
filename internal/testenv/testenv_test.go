package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	Clear()
	os.Exit(m.Run())
}

func TestClear(t *testing.T) {
	places := []string{"CENTURION", "CENTURION_STORE", "CENTURION_WORKTREES", "CENTURION_POOL_DATABASE", "FORMA_HOME",
		"PLANAR_HOME", "LEGATUS_HOME", "XDG_STATE_HOME", "GIT_DIR", "LGS_GIT"}
	kept := []string{"PATH", "HOME", "LGS_E2E_FORMA"}
	t.Setenv(Cleared, "")
	for _, name := range append(places, kept...) {
		t.Setenv(name, "/a/place")
	}
	Clear()
	for _, name := range places {
		if v, set := os.LookupEnv(name); set {
			t.Error(name, "is still", v)
		}
	}
	for _, name := range kept {
		if os.Getenv(name) != "/a/place" {
			t.Error(name, "was changed")
		}
	}
	// A process a test starts keeps what it was given.
	t.Setenv("FORMA_HOME", "/given")
	Clear()
	if os.Getenv("FORMA_HOME") != "/given" {
		t.Error("cleared twice")
	}
}

// Every test program clears, whatever it tests today.
func TestEveryTestProgramClears(t *testing.T) {
	calls := map[string]bool{}
	for _, root := range []string{"../../cmd", ".."} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, "_test.go") {
				return err
			}
			data, err := os.ReadFile(p)
			dir := filepath.Dir(p)
			calls[dir] = calls[dir] || strings.Contains(string(data), "Clear()")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for dir, clears := range calls {
		if !clears {
			t.Error("no TestMain clears the environment in", dir)
		}
	}
}
