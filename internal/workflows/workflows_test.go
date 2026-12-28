// Package workflows_test holds the workflows in workflows/ to what an install
// and Centurion need of them.
package workflows_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/profile"
)

const root = "../../workflows"

// frozen is each workflow's version with the digest of its files. Centurion
// freezes what it installed under a name and version, so a change to a file
// needs the next version: raise "version" in bundle.json and write both here.
var frozen = map[string]struct {
	version int
	digest  string
}{
	"assess-draft":    {2, "f02f12151db28f3ba76571d4e70265dcc89c9e0ac067e57323509f3dfce384c8"},
	"assess":          {2, "04e293be16834db3ac026c582690fe71ba6edb4d4cd5e18673f6cd72db156e30"},
	"build":           {7, "c44fbe677bdb2a3162f883ddaaf62e63b13885ee09c8d2525f557f39794c5d5f"},
	"build-draft":     {1, "8ce240d19717a5f1f50a8a67f3e7f39d8276e3d875c4866961e6ee680aec8d34"},
	"build-unit":      {5, "8b6644e5285a6dcfa7ed8b70dfa930cb2e856113c4b1ac6e529b8b8d8601d3a4"},
	"catch-up":        {3, "c10244d0aec7cbdcfb3e8f4023a3cbd14adb01fbda37d0200a67ae738a3e773d"},
	"catch-up-draft":  {1, "b399c63f7415af9688dd6497721f3dec2a15ac9265f6b2ef5fbce3b7ec463570"},
	"onboard":         {3, "2c0ef3053118d3440f88d720cf4b88011bc3d41b3fcdbfdf9a6e289f00b39a09"},
	"onboard-propose": {1, "551590acab430cb2e51d6b46985195ab042784d894b84a94b3d30d6b7431e0cc"},
	"repair":          {3, "6a0a06781ba30d4613715ca8a703c0f5fc8ef76b4fbf58cc1de91e3720b545ac"},
	"repair-propose":  {1, "d2bbbd011a2494dd6c5604495af2dd44bd3ac11745f9b848d689c6839d4b1c0e"},
	"review":          {3, "2963a7fd79325211734458935d4e13b1de2bcc20154896da7bc65270e808ed5a"},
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

// A command of a step gets PATH only when the grant passes it from the daemon,
// or allows it and whoever starts the run puts it in the input. lgs does not
// put it in the input of an assessment, a build or a review; that it does for
// the others is tested where their runs are started, in internal/cli.
func TestAStepIsGivenPATH(t *testing.T) {
	sent := map[string]bool{"catch-up": true, "onboard": true, "repair": true}
	bundles, err := filepath.Glob(filepath.Join(root, "*", "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range bundles {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var b struct {
			Grants []struct {
				Capability string
				Limits     struct {
					Env struct{ Pass, Allow []string }
				}
			}
		}
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(p, err)
		}
		name := filepath.Base(filepath.Dir(p))
		for _, g := range b.Grants {
			env := g.Limits.Env
			if g.Capability == "process.exec" && !slices.Contains(env.Pass, "PATH") && !(sent[name] && slices.Contains(env.Allow, "PATH")) {
				t.Errorf("%s: the steps get no PATH", name)
			}
		}
	}
}

// Without a built Centurion the workflows do not run here: this holds them to
// giving every step and every unit run the profiles the build was started with.
func TestTheWorkflowsPassTheProfilesOn(t *testing.T) {
	for name, wants := range map[string][]string{
		"build":      {"value.project, value.profiles, value.held = input.project, input.profiles, held", "env = input.env, profiles = input.profiles,"},
		"build-unit": {"value.profiles = input.profiles"},
	} {
		data, err := os.ReadFile(filepath.Join(root, name, "main.lua"))
		if err != nil {
			t.Fatal(err)
		}
		// Each place that starts unit runs: the build and the patches.
		for _, want := range wants {
			least := 1
			if strings.HasPrefix(want, "env = ") {
				least = 2
			}
			if strings.Count(string(data), want) < least {
				t.Errorf("%s: %q is there fewer than %d times", name, want, least)
			}
		}
	}
}

// A step of a build that runs commands ends after four hours. The bundles and
// the profile say it in their own words: they agree.
func TestTheHourOfAStepIsSaidAlike(t *testing.T) {
	const step = 4 * time.Hour
	if got := time.Duration(profile.MostSeconds) * time.Second; got != step-5*time.Minute {
		t.Error("a command of a profile may take", got, "of a step's", step)
	}
	ms := fmt.Sprint(step.Milliseconds())
	// The review runs no command of a profile: its steps keep their hour.
	for _, name := range []string{"build", "build-unit"} {
		data, err := os.ReadFile(filepath.Join(root, name, "bundle.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"max_deadline_ms": `+ms+",") {
			t.Error(name, "does not grant a step", step)
		}
	}
	for _, name := range []string{"build", "build-unit"} {
		data, err := os.ReadFile(filepath.Join(root, name, "main.lua"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "local CHECK_MS = "+ms+"\n") {
			t.Error(name, "does not give a step that runs commands", step)
		}
	}
}
