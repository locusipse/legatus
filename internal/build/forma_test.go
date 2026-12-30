package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// Only what 'forma spec' writes, the .md files directly in the folder, counts
// as a spec that is not committed.
func TestUncommittedSpecsAreTheMarkdownFiles(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("HOME", folder)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if out, err := exec.Command("git", "-C", folder, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	for _, name := range []string{"specs/a.md", "specs/.DS_Store", "specs/.a.md.swp", "specs/notes.txt", "specs/old/b.md"} {
		p := filepath.Join(folder, "generated", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := uncommitted(t.Context(), folder, []string{"generated/specs"})
	if err != nil || !slices.Equal(got, []string{"generated/specs/a.md"}) {
		t.Fatalf("%q %v", got, err)
	}
}
