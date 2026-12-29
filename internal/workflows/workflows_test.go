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
	"assess-draft":    {3, "e924366be9904ef38ed20a82bf97f15efb9d87238620d5b999aef9bd18ec4cd9"},
	"assess":          {3, "dd1daad0189a650db3b0ac79316bf6f2f0e8aed21ae1acb07672586d75d79bf0"},
	"build":           {9, "76c01eccd2cf25a59177713bfebb583be86082cb18e8aa18b66892939a5c4dc9"},
	"build-draft":     {2, "84461ab72139d043320c69959318264123ae28a79ca53f16dab6ed9c8c4a5643"},
	"build-unit":      {6, "87afa658d4ba9d7e4a14648c748657c85d023ffa00834c7bf8705fb01b12cba8"},
	"catch-up":        {4, "7f9101b84d098be83ba6a0c4c40462d5d5638c06f203f7358f274c706add2689"},
	"catch-up-draft":  {2, "3374646600cc7aa1b69940c400bacbad82b928833cc5f16542a5f9cf16e3badb"},
	"onboard":         {4, "b2ef79576dd9e13505870222fd2a672a7f429a3c8dbfea27a12776576203f3d1"},
	"onboard-propose": {2, "9536aeeec923537bc25ad8b6fa08b96719aa8d98f9f28e58414f66589fd23501"},
	"repair":          {4, "63a695368fb076a1a06c9dfe2c90c9b3fa61a5411ff2d4758d9b318185cb9809"},
	"repair-propose":  {2, "8e068dd3a2893b0f6e897c979663b20e2fee9b2ab844d0c789d4cf799ae1f663"},
	"review":          {4, "75d3c68c116c4ebdee8631707a61291a6254a6d8d99a8f8e41544ddbac54de34"},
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
	runs := 0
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
			Needs []struct {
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
		for _, g := range b.Needs {
			env := g.Limits.Env
			if g.Capability == "process.exec" {
				runs++
			}
			if g.Capability == "process.exec" && !slices.Contains(env.Pass, "PATH") && !(sent[name] && slices.Contains(env.Allow, "PATH")) {
				t.Errorf("%s: the steps get no PATH", name)
			}
		}
	}
	if runs == 0 {
		t.Error("no workflow runs a step")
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
