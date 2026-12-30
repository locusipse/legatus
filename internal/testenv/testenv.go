// Package testenv keeps a test run from the places of the person who runs it.
package testenv

import (
	"os"
	"slices"
	"strings"
)

// Cleared is set once a test program has cleared its environment.
const Cleared = "LGS_TEST_CLEARED"

// The variables that name a place a test must not reach, by the start of their
// names and by name.
var (
	prefixes = []string{"CENTURION", "FORMA", "PLANAR", "LEGATUS", "CTRN", "EXPLORER_", "XDG_", "GIT_"}
	names    = []string{"LGS_GIT", "CLAUDE_CONFIG_DIR", "CODEX_HOME"}
)

// Names reports whether the variable name is one that Clear unsets.
func Names(name string) bool {
	return slices.Contains(names, name) || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// Clear unsets every such variable of this process. Every test program calls it
// in its TestMain, after it has seen that it is not run as a helper: a process
// that a test starts keeps what the test gave it.
func Clear() {
	if os.Getenv(Cleared) != "" {
		return
	}
	for _, set := range os.Environ() {
		if name, _, _ := strings.Cut(set, "="); Names(name) {
			os.Unsetenv(name)
		}
	}
	os.Setenv(Cleared, "1")
}
