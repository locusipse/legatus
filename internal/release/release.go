// Package release reads a release: its manifest, release.txt (format 1),
// and its SHA256SUMS file.
package release

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Format is the only release.txt format this program reads.
const Format = 1

// Components are the parts every release ships for every platform. A release
// may hold more, such as Planar Explorer, which earlier releases lack.
var Components = []string{"forma", "planar", "centurion", "centurion-explorer"}

// Workflows is the component with Legatus's own workflows: files in share/ and
// no program. A release made before it exists has none.
const Workflows = "legatus"

// Asset is one archive of one component for one platform.
type Asset struct {
	Component string
	Version   string
	Platform  string
	Repo      string // owner/name
	Tag       string
	File      string
	SHA256    string // lowercase hex
}

// Manifest is a parsed release.txt.
type Manifest struct {
	FormaExplorer string // version embedded in the Forma executable
	Release       string
	Assets        []Asset
}

var (
	safeName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]*$`)
	repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	hexSum   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Safe reports whether name may be used in a path or in JSON: letters,
// digits and . _ + - only, not starting with a dot.
func Safe(name string) bool { return safeName.MatchString(name) }

// Parse reads release.txt. The first line that is neither blank nor a
// comment must be "format 1"; every asset line is checked, whatever its
// platform, so a manifest with one bad line is refused whole.
func Parse(r io.Reader) (Manifest, error) {
	var m Manifest
	sc := bufio.NewScanner(r)
	sawFormat := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if !sawFormat {
			if line != fmt.Sprintf("format %d", Format) {
				return Manifest{}, fmt.Errorf("release manifest is not format %d: %s", Format, line)
			}
			sawFormat = true
			continue
		}
		switch f[0] {
		case "release":
			if m.Release == "" && len(f) >= 2 {
				m.Release = f[1]
			}
		case "forma-explorer":
			if len(f) != 2 || !Safe(f[1]) || m.FormaExplorer != "" {
				return Manifest{}, fmt.Errorf("invalid forma-explorer version")
			}
			m.FormaExplorer = f[1]
		case "asset":
			a, err := parseAsset(f)
			if err != nil {
				return Manifest{}, err
			}
			m.Assets = append(m.Assets, a)
		}
	}
	if err := sc.Err(); err != nil {
		return Manifest{}, fmt.Errorf("read release manifest: %w", err)
	}
	if !sawFormat {
		return Manifest{}, fmt.Errorf("release manifest is not format %d: it is empty", Format)
	}
	if !Safe(m.Release) {
		return Manifest{}, fmt.Errorf("release manifest has no valid release name")
	}
	return m, nil
}

func parseAsset(f []string) (Asset, error) {
	if len(f) != 8 {
		return Asset{}, fmt.Errorf("bad asset line: want 7 fields, got %d: %s", len(f)-1, strings.Join(f, " "))
	}
	a := Asset{Component: f[1], Version: f[2], Platform: f[3], Repo: f[4], Tag: f[5], File: f[6], SHA256: f[7]}
	for _, s := range []string{a.Component, a.Version, a.Tag, a.File} {
		if !Safe(s) {
			return Asset{}, fmt.Errorf("unsafe asset line for %s: %q", a.Component, s)
		}
	}
	if !Safe(a.Platform) {
		return Asset{}, fmt.Errorf("unsafe asset line for %s: platform %q", a.Component, a.Platform)
	}
	if !repoName.MatchString(a.Repo) {
		return Asset{}, fmt.Errorf("bad repository for %s: %s", a.Component, a.Repo)
	}
	if !hexSum.MatchString(a.SHA256) {
		return Asset{}, fmt.Errorf("bad sha256 for %s", a.File)
	}
	return a, nil
}

// For returns the assets for one platform, in manifest order, and refuses
// a release with none, with one component listed twice, or without one of
// Components and the Forma Explorer version.
func (m Manifest) For(platform string) ([]Asset, error) {
	var out []Asset
	seen := map[string]bool{}
	for _, a := range m.Assets {
		if a.Platform != platform {
			continue
		}
		if seen[a.Component] {
			return nil, fmt.Errorf("release %s lists %s twice for %s", m.Release, a.Component, platform)
		}
		seen[a.Component] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("release %s has nothing for %s", m.Release, platform)
	}
	for _, c := range Components {
		if !seen[c] {
			return nil, fmt.Errorf("release %s is incomplete for %s: it has no %s", m.Release, platform, c)
		}
	}
	if m.FormaExplorer == "" {
		return nil, fmt.Errorf("release %s is incomplete: it names no Forma Explorer version", m.Release)
	}
	return out, nil
}

// ParseSums reads a SHA256SUMS file ("<hex>  <file>" per line, as
// sha256sum and shasum write it) into a map from file name to checksum.
func ParseSums(r io.Reader) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 || !hexSum.MatchString(f[0]) {
			return nil, fmt.Errorf("bad SHA256SUMS line: %s", line)
		}
		name := strings.TrimPrefix(f[1], "*") // binary mode marker
		if _, dup := sums[name]; dup {
			return nil, fmt.Errorf("SHA256SUMS lists %s twice", name)
		}
		sums[name] = f[0]
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read SHA256SUMS: %w", err)
	}
	return sums, nil
}
