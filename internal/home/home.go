// Package home says where an install and each tool's home are, and what
// setting a tool reads to find its own.
package home

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/manifest"
)

// Env is the environment variable that names the Legatus home.
const Env = "LEGATUS_HOME"

// Tool is one of the tools lgts installs and passes commands to.
type Tool struct {
	// Name is the tool's program, its folder in the home and its lgts command.
	Name string
	// Setting is the environment variable the tool reads its home from.
	Setting string
	// Default is the tool's own home, relative to the user's home.
	Default string
	// VersionArgs make the tool print its version and do nothing else.
	VersionArgs []string
}

// Tools are the tools an install holds.
var Tools = []Tool{
	{Name: "forma", Setting: "FORMA_HOME", Default: ".forma", VersionArgs: []string{"--version"}},
	{Name: "planar", Setting: "PLANAR_HOME", Default: ".planar", VersionArgs: []string{"--version"}},
	{Name: "centurion", Setting: "CENTURION_HOME", Default: ".centurion", VersionArgs: []string{"version"}},
}

// Lookup returns the tool of that name.
func Lookup(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// ToolOf returns the tool whose home a release component uses.
func ToolOf(component string) (Tool, bool) {
	switch component {
	case "centurion-explorer":
		component = "centurion"
	case "planar-explorer":
		component = "planar"
	}
	return Lookup(component)
}

// Dir is the Legatus home: $LEGATUS_HOME; else the home the running program
// self is installed in; else ~/.legatus. The path must be absolute.
func Dir(self string) (string, error) {
	h := os.Getenv(Env)
	if h == "" && filepath.Base(self) == "lgts" && filepath.Base(filepath.Dir(self)) == "bin" {
		candidate := filepath.Dir(filepath.Dir(self))
		if _, err := os.Stat(filepath.Join(candidate, "manifest.json")); err == nil {
			h = candidate
		}
	}
	if h == "" {
		u, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the user's home directory: %w", err)
		}
		h = filepath.Join(u, ".legatus")
	}
	if !filepath.IsAbs(h) {
		return "", fmt.Errorf("%s must be an absolute path: %s", Env, h)
	}
	return recorded(filepath.Clean(h)), nil
}

// recorded returns the spelling of h that the install in it was made with.
// Its launchers hold that spelling, so another path to the same folder, such
// as one with its links followed, must not replace it.
func recorded(h string) string {
	m, err := manifest.Read(h)
	if err != nil || !filepath.IsAbs(m.Home) {
		return h
	}
	now, err1 := os.Stat(h)
	then, err2 := os.Stat(m.Home)
	if err1 != nil || err2 != nil || !os.SameFile(now, then) {
		return h
	}
	return filepath.Clean(m.Home)
}
