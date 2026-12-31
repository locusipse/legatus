package cli

// Legatus's plugin for Claude Code and Codex comes with an install as files.
// Registering it changes a host's settings, so a person does that: lgs says
// with which commands.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/locusipse/legatus/internal/textual"
)

// The hosts, and what loads the plugin into each and takes a new version over.
var pluginHosts = []struct {
	program      string
	load, update []string
}{
	{"claude",
		[]string{"claude plugin marketplace add %s", "claude plugin install legatus@legatus"},
		[]string{"claude plugin marketplace update legatus", "claude plugin update legatus@legatus"}},
	{"codex",
		[]string{"codex plugin marketplace add %s", "codex plugin add legatus@legatus"},
		[]string{"codex plugin add legatus@legatus"}},
}

// pluginVersion is the version of the plugin the home holds, or "" without one.
func pluginVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "share", "legatus", "plugins", "legatus", ".claude-plugin", "plugin.json"))
	if err != nil {
		return ""
	}
	var manifest struct{ Version string }
	if json.Unmarshal(data, &manifest) != nil {
		return ""
	}
	return manifest.Version
}

// pluginHint says how to load a plugin that an install brought, or how to take
// another version of it over; had is the version from before. It names the hosts
// that are on PATH, and both when neither is.
func (a *app) pluginHint(dir, had string) {
	now := pluginVersion(dir)
	if now == "" || now == had {
		return
	}
	var found []int
	for i, host := range pluginHosts {
		if _, err := exec.LookPath(host.program); err == nil {
			found = append(found, i)
		}
	}
	if len(found) == 0 {
		found = []int{0, 1}
	}
	var lines []string
	for _, i := range found {
		commands := pluginHosts[i].load
		if had != "" {
			commands = pluginHosts[i].update
		}
		for _, line := range commands {
			lines = append(lines, strings.Replace(line, "%s", textual.ShellWord(filepath.Join(dir, "share", "legatus")), 1))
		}
	}
	what := "lgs has a plugin for Claude Code and Codex, which reads this machine and proposes settings. To load it, run"
	if had != "" {
		what = "the Legatus plugin has another version. Where you loaded it, run"
	}
	a.say("%s:\n%s", what, strings.Join(lines, "\n"))
}
