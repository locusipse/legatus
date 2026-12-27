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
	"build":           {5, "791691de84fba7c3a8a4b6f8a5fb03ad016ebe84a03d5ff36a1ef9ba1e0eeee8"},
	"build-draft":     {1, "e3599aa15a73c840ccf5082ba140ea6633d23a01aa484032bd47d58df715c9ba"},
	"build-unit":      {3, "12b69e94df4959314cbc74269df49695bf0d4fc03dca03bb244316ea60b68d7d"},
	"catch-up":        {3, "c10244d0aec7cbdcfb3e8f4023a3cbd14adb01fbda37d0200a67ae738a3e773d"},
	"catch-up-draft":  {1, "b399c63f7415af9688dd6497721f3dec2a15ac9265f6b2ef5fbce3b7ec463570"},
	"onboard":         {3, "2c0ef3053118d3440f88d720cf4b88011bc3d41b3fcdbfdf9a6e289f00b39a09"},
	"onboard-propose": {1, "551590acab430cb2e51d6b46985195ab042784d894b84a94b3d30d6b7431e0cc"},
	"repair":          {3, "6a0a06781ba30d4613715ca8a703c0f5fc8ef76b4fbf58cc1de91e3720b545ac"},
	"repair-propose":  {1, "d2bbbd011a2494dd6c5604495af2dd44bd3ac11745f9b848d689c6839d4b1c0e"},
	"review":          {3, "f2cc5f425876407d17609187c61b561e41531a80e80a357ce5b7b047115d7f58"},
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
