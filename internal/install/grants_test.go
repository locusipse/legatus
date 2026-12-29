package install

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// What a bundle needs is granted by absolute path: an install leaves none of
// the words a release names the paths by.
func TestNoPlaceholderIsLeftInNeeds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../workflows")); err != nil {
		t.Fatal(err)
	}
	in := &Installer{Home: "/h"}
	if err := in.renderGrants(dir); err != nil {
		t.Fatal(err)
	}
	bundles, err := filepath.Glob(filepath.Join(dir, "*", "bundle.json"))
	if err != nil || len(bundles) == 0 {
		t.Fatal(bundles, err)
	}
	granted := 0
	for _, p := range bundles {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("@LGS@")) || bytes.Contains(data, []byte("@WORK@")) {
			t.Error(p, "keeps a placeholder")
		}
		granted += bytes.Count(data, []byte(`"/h/bin/lgs"`))
	}
	if granted == 0 {
		t.Error("no bundle names the program")
	}
}
