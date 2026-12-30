//go:build darwin || linux

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/testenv"
)

// An end-to-end test writes nowhere that a variable of the person's names.
func TestTheEndToEndTestsKeepFromThePersonsPlaces(t *testing.T) {
	if os.Getenv("LGS_E2E_CENTURION") == "" {
		t.Skip("set LGS_E2E_CENTURION, LGS_E2E_CENTURIOND, LGS_E2E_FORMA and LGS_E2E_PLANAR to built programs")
	}
	t.Parallel()
	theirs := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRepairAndCatchUpWithTheRealPrograms$", "-test.count=1", "-test.timeout=10m")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(set string) bool { return strings.HasPrefix(set, testenv.Cleared+"=") })
	for _, name := range []string{"CENTURION", "CENTURION_HOME", "CENTURION_STORE", "CENTURION_WORKTREES", "CENTURION_DATABASE",
		"CENTURION_POOL_DATABASE", "FORMA_HOME", "FORMA_PLANAR", "PLANAR_HOME", "LEGATUS_HOME",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		cmd.Env = append(cmd.Env, name+"="+filepath.Join(theirs, name))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Error(err, string(out))
	}
	found, err := os.ReadDir(theirs)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Error("written:", f.Name())
	}
}
