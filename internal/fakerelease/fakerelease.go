// Package fakerelease writes a release of small shell scripts that stand in
// for the tools, for tests. No test runs a real tool.
package fakerelease

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/release"
)

// Components maps each component to its archive: path to content.
type Components map[string]map[string]string

// listing answers `centurion workflow list --json`: $CENTURION_HOME/listing.json
// if there is one, else a folder without problems for each table of config.toml.
const listing = `if [ "${1:-} ${2:-} ${3:-}" = "workflow list --json" ]; then
  [ -f "$CENTURION_HOME/listing.json" ] && exec cat "$CENTURION_HOME/listing.json"
  printf '{"format":"centurion.workflows.v1","folders":['
  sed -n 's/^\[workflow_folder\."\(.*\)"\]$/\1/p' "$CENTURION_HOME/config.toml" |
    awk '{printf "%s{\"entry\":\"%s\",\"problems\":[]}", sep, $0; sep=","}'
  printf '],"workflows":[]}\n'
  exit 0
fi
`

// Script is a fake program. It answers --version and version, records any
// other centurion command in $CENTURION_HOME/calls, prints its settings and
// arguments, and exits with $FAKE_EXIT.
func Script(name, rel string) string {
	s := "#!/bin/sh\ncase \"${1:-}\" in --version|version) echo '" + name + " " + rel + "'; exit 0 ;; esac\n"
	if name == "centurion" {
		s += listing
		s += `[ -z "${CENTURION_HOME:-}" ] || echo "$* database=${CENTURION_DATABASE:-}" >>"$CENTURION_HOME/calls"` + "\n"
	}
	s += "echo 'program=" + name + " release=" + rel + "'\n"
	for _, v := range []string{"FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "EXPLORER_DAEMON_COMMAND", "EXPLORER_CENTURION",
		"PLANAR_EXPLORER", "PLANAR_EXPLORER_PLANAR", "PLANAR_EXPLORER_FORMA", "PLANAR_INSTALLED_EXPLORER"} {
		s += `echo "` + v + `=${` + v + `:-}"` + "\n"
	}
	return s + "for a in \"$@\"; do printf 'arg=[%s]\\n' \"$a\"; done\nexit \"${FAKE_EXIT:-0}\"\n"
}

// Standard is the full set of components of release rel, with Centurion's
// plugin in share/.
func Standard(rel string) Components {
	bin := func(names ...string) map[string]string {
		files := map[string]string{}
		for _, n := range names {
			files["bin/"+n] = Script(n, rel)
		}
		return files
	}
	c := Components{
		"forma":              bin("forma"),
		"planar":             bin("planar"),
		"centurion":          bin("centurion", "centuriond"),
		"centurion-explorer": bin("centurion-explorer"),
		"planar-explorer":    bin("planar-explorer"),
	}
	c["centurion"]["share/centurion/plugin.json"] = "plugin-" + rel
	return c
}

// WithoutPlanarExplorer makes c the components of a release made before
// Planar Explorer was one.
func WithoutPlanarExplorer(c Components) Components {
	delete(c, "planar-explorer")
	return c
}

// WithWorkflows adds to c a folder of workflows for each tool: Legatus's in a
// component of its own, another tool's in that tool's component.
func WithWorkflows(c Components, tools ...string) Components {
	for _, tool := range tools {
		if tool == release.Workflows {
			c[tool] = map[string]string{}
		}
		c[tool]["share/"+tool+"/workflows/workflows.json"] = `{"schema_version":1,"prefix":"` + tool + `"}`
	}
	return c
}

// Sum is the SHA-256 of data.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Archive packs files, all executable, as a gzipped tar.
func Archive(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		body := []byte(files[n])
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Write writes release rel into dir: one archive per component,
// release.txt, program as lgs for platform, and SHA256SUMS. It replaces the
// release already there.
func Write(t testing.TB, dir, rel, platform string, comps Components, program []byte) string {
	t.Helper()
	write := func(name string, data []byte, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	lines := []string{fmt.Sprintf("format %d", release.Format), "release " + rel, "forma-explorer " + rel}
	names := make([]string, 0, len(comps))
	for c := range comps {
		names = append(names, c)
	}
	sort.Strings(names)
	for _, c := range names {
		file := fmt.Sprintf("%s-%s-%s.tar.gz", c, rel, platform)
		data := Archive(t, comps[c])
		write(file, data, 0o644)
		lines = append(lines, fmt.Sprintf("asset %s %s %s locusipse/%s v%s %s %s", c, rel, platform, c, rel, file, Sum(data)))
	}
	text := []byte(strings.Join(lines, "\n") + "\n")
	write("release.txt", text, 0o644)
	write("lgs-"+platform, program, 0o755)
	write("SHA256SUMS", []byte(Sum(text)+"  release.txt\n"+Sum(program)+"  lgs-"+platform+"\n"), 0o644)
	return dir
}
