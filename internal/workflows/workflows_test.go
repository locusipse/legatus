// Package workflows_test holds the workflows in workflows/ to what an install
// and Centurion need of them.
package workflows_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const root = "../../workflows"

// frozen is each workflow's version with the digest of its files. Centurion
// freezes what it installed under a name and version, so a change to a file
// needs the next version: raise "version" in bundle.json and write both here.
var frozen = map[string]struct {
	version int
	digest  string
}{
	"catch-up":        {1, "ece13f1e2d56b89cbc98326e1cd0d0c9355a26156020e99419b13576a1a6a7cf"},
	"catch-up-draft":  {1, "b399c63f7415af9688dd6497721f3dec2a15ac9265f6b2ef5fbce3b7ec463570"},
	"handoff":         {1, "d4fe9d8b905cb920a486c5c78a1cd0eb370c4cf56c1de69a8b27c2ebee3458cc"},
	"onboard":         {1, "bc76889b083231728887eb6976ea826124e5ad130e77010c191198d2d4349a33"},
	"onboard-propose": {1, "551590acab430cb2e51d6b46985195ab042784d894b84a94b3d30d6b7431e0cc"},
	"repair":          {1, "7ee561e619659e41fff6bc770b44579bce26c1c186e3a033a04ded324c8e94a4"},
	"repair-propose":  {1, "d2bbbd011a2494dd6c5604495af2dd44bd3ac11745f9b848d689c6839d4b1c0e"},
}

func TestAChangedWorkflowHasAChangedVersion(t *testing.T) {
	bundles, err := filepath.Glob(filepath.Join(root, "*", "bundle.json"))
	if err != nil || len(bundles) != len(frozen) {
		t.Fatal(bundles, err)
	}
	for _, p := range bundles {
		name := filepath.Base(filepath.Dir(p))
		var b struct {
			Name    string
			Version int
			Entry   string
		}
		sum := sha256.New()
		for _, file := range []string{"bundle.json", "main.lua"} {
			data, err := os.ReadFile(filepath.Join(root, name, file))
			if err != nil {
				t.Fatal(err)
			}
			if file == "bundle.json" {
				if err := json.Unmarshal(data, &b); err != nil {
					t.Fatal(p, err)
				}
			}
			sum.Write(data)
		}
		got := hex.EncodeToString(sum.Sum(nil))
		if want := frozen[name]; b.Name != name || b.Entry != "main.lua" || b.Version != want.version || got != want.digest {
			t.Errorf("%s: name %s, version %d, digest %s", name, b.Name, b.Version, got)
		}
	}
}
