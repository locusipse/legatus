package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// pluginRelease is release rel of the fake tools with Legatus's plugin at
// version.
func pluginRelease(t *testing.T, rel, version string) string {
	t.Helper()
	platform, err := hostPlatform()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	comps := fake.WithWorkflows(fake.Standard(rel), "legatus")
	comps["legatus"]["share/legatus/.claude-plugin/marketplace.json"] = `{"name":"legatus"}`
	comps["legatus"]["share/legatus/plugins/legatus/.claude-plugin/plugin.json"] = `{"name":"legatus","version":"` + version + `"}`
	return fake.Write(t, t.TempDir(), rel, platform, comps, program)
}

func host(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

func heard(t *testing.T, said string, want, not []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(said, w) {
			t.Errorf("no %q in:\n%s", w, said)
		}
	}
	for _, n := range not {
		if strings.Contains(said, n) {
			t.Errorf("%q in:\n%s", n, said)
		}
	}
}

func TestInstallSaysHowToLoadThePlugin(t *testing.T) {
	for name, tc := range map[string]struct {
		hosts     []string
		want, not []string
	}{
		"both hosts":  {[]string{"claude", "codex"}, []string{"claude plugin install legatus@legatus", "codex plugin add legatus@legatus"}, nil},
		"Claude Code": {[]string{"claude"}, []string{"claude plugin install legatus@legatus"}, []string{"codex plugin"}},
		"Codex":       {[]string{"codex"}, []string{"codex plugin add legatus@legatus"}, []string{"claude plugin"}},
		"no host":     {nil, []string{"claude plugin install legatus@legatus", "codex plugin add legatus@legatus"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			home, _ := installed(t)
			host(t, tc.hosts...)
			said := lgs(t, "install", "--from-dir", pluginRelease(t, "2", "0.1.0"))
			heard(t, said, tc.want, tc.not)
			// The folder to register is the one the install wrote.
			folder := filepath.Join(home, "share", "legatus")
			if _, err := os.Stat(filepath.Join(folder, ".claude-plugin", "marketplace.json")); err != nil {
				t.Fatal(err)
			}
			heard(t, said, []string{"plugin marketplace add " + folder}, nil)
		})
	}
}

func TestInstallSaysNothingOfAPluginThatDidNotChange(t *testing.T) {
	installed(t)
	host(t, "claude", "codex")
	heard(t, lgs(t, "install"), nil, []string{"plugin"})
	lgs(t, "install", "--from-dir", pluginRelease(t, "2", "0.1.0"))
	heard(t, lgs(t, "install"), nil, []string{"plugin"})
	heard(t, lgs(t, "install", "--from-dir", pluginRelease(t, "3", "0.1.0")), nil, []string{"plugin"})
}

func TestANewVersionOfThePluginSaysHowToTakeItOver(t *testing.T) {
	installed(t)
	host(t, "claude", "codex")
	lgs(t, "install", "--from-dir", pluginRelease(t, "2", "0.1.0"))
	said := lgs(t, "install", "--from-dir", pluginRelease(t, "3", "0.2.0"))
	heard(t, said, []string{"claude plugin update legatus@legatus", "codex plugin add legatus@legatus"},
		[]string{"marketplace add"})
	says := lgs(t, "install", "--from-dir", pluginRelease(t, "4", "0.1.0"))
	heard(t, says, []string{"the Legatus plugin has another version"}, []string{"new version"})
}
