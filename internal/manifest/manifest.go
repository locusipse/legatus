// Package manifest reads and writes the installed manifest,
// <home>/manifest.json (format 1), which says what is installed.
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/atomicfile"
)

// Format is the only manifest.json format this program reads and writes.
const Format = 1

// Product tells a Legatus manifest from another program's manifest.json.
const Product = "legatus"

// Name is the manifest's file name in the home directory.
const Name = "manifest.json"

// Component is one installed component.
type Component struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Repo    string   `json:"repo"`
	Tag     string   `json:"tag"`
	File    string   `json:"file"`
	SHA256  string   `json:"sha256"`
	Bin     []string `json:"bin"`
	// Share lists the entries of the component's share/ directory, each
	// copied into <home>/share as a directory the installer owns, so that
	// its path stays valid after the release it came from is removed.
	Share []string `json:"share"`
}

// Manifest is manifest.json.
type Manifest struct {
	Format          int    `json:"format"`
	Product         string `json:"product"`
	Home            string `json:"home"`
	Release         string `json:"release"`
	PreviousRelease string `json:"previous_release"`
	Platform        string `json:"platform"`
	Source          string `json:"source"`
	InstalledAt     string `json:"installed_at"`
	// ProgramSHA256 is the checksum of the lgts that was put in bin/.
	ProgramSHA256 string `json:"lgts_sha256"`
	// FormaExplorer is the version of the viewer embedded in Forma.
	FormaExplorer string      `json:"forma_explorer"`
	Components    []Component `json:"components"`
	// Launchers maps each launcher's name in bin/ to its checksum.
	Launchers map[string]string `json:"launchers"`
}

// ErrNotInstalled means the home directory has no manifest.json.
var ErrNotInstalled = errors.New("nothing is installed")

// Read reads home/manifest.json. It returns ErrNotInstalled, wrapped, when
// the file does not exist, and refuses any format but Format and any other
// program's manifest.
func Read(home string) (Manifest, error) {
	path := filepath.Join(home, Name)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, fmt.Errorf("%w in %s", ErrNotInstalled, home)
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("read %s: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if m.Format != Format {
		return Manifest{}, fmt.Errorf("%s is format %d; this program reads format %d", path, m.Format, Format)
	}
	if m.Product != Product {
		return Manifest{}, fmt.Errorf("%s was not written by lgts", path)
	}
	return m, nil
}

// Write replaces home/manifest.json in one rename.
func Write(home string, m Manifest) error {
	m.Format = Format
	m.Product = Product
	if m.Components == nil {
		m.Components = []Component{}
	}
	if m.Launchers == nil {
		m.Launchers = map[string]string{}
	}
	for i := range m.Components {
		if m.Components[i].Bin == nil {
			m.Components[i].Bin = []string{}
		}
		if m.Components[i].Share == nil {
			m.Components[i].Share = []string{}
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	return atomicfile.Write(filepath.Join(home, Name), append(data, '\n'), 0o644)
}
