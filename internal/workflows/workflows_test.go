// Package workflows_test holds the workflows in workflows/ to what an install
// and Centurion need of them.
package workflows_test

import (
	"bytes"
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
	"assess":          {4, "827d4472938d298875419038d9a10facfa89090674e92ac779e47ba151a81aee"},
	"build":           {11, "c5682bab69e1e5fc0e5bf96734adb8668011d4e4a87570614dc615a93291d793"},
	"build-draft":     {2, "84461ab72139d043320c69959318264123ae28a79ca53f16dab6ed9c8c4a5643"},
	"build-unit":      {7, "bd173cf07fb8ac6ea6afce8bfe0866034ba39df13575acebe3f70940b7bff444"},
	"catch-up":        {5, "e0e36b796cf75c82d1dabee3807a924d982538f66017a15323eb58e0ae8bd048"},
	"catch-up-draft":  {2, "3374646600cc7aa1b69940c400bacbad82b928833cc5f16542a5f9cf16e3badb"},
	"onboard":         {5, "5631ab96db7bcef1bef091ced24a64ad497b5014e4e7e87064956d3ef45f77cc"},
	"onboard-propose": {2, "9536aeeec923537bc25ad8b6fa08b96719aa8d98f9f28e58414f66589fd23501"},
	"repair":          {5, "818d69a362a9495ba10261de5810df7dcb70c5f3d2fbb56bce13436a5f209fc5"},
	"repair-propose":  {2, "8e068dd3a2893b0f6e897c979663b20e2fee9b2ab844d0c789d4cf799ae1f663"},
	"review":          {5, "05bb9ed79e52fe0701827ce440f138745b5f4729f51f789fbbef6d18dfc77c10"},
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

// What a workflow runs, and where, is what its start names: no manifest holds a
// path of a machine, so that nothing is granted that the start did not say, and
// a start cannot do without saying it. A run that starts one that runs commands
// passes both on.
func TestNeedsNameTheProgramAndFolderOfTheStart(t *testing.T) {
	bundles, err := filepath.Glob(filepath.Join(root, "*", "bundle.json"))
	if err != nil || len(bundles) == 0 {
		t.Fatal(bundles, err)
	}
	runs := 0
	for _, p := range bundles {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var b struct {
			Input struct{ Required map[string]string } `json:"input_contract"`
			Needs []struct {
				Capability string
				Limits     map[string]json.RawMessage
			}
		}
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(p, err)
		}
		for _, n := range b.Needs {
			if n.Capability != "process.exec" {
				continue
			}
			runs++
			for field, want := range map[string]string{"worktree": `{"from_input":"work"}`, "programs": `[{"from_input":"lgs"}]`} {
				var got bytes.Buffer
				if err := json.Compact(&got, n.Limits[field]); err != nil || got.String() != want {
					t.Errorf("%s: %s is %s %v, not %s", p, field, got.String(), err, want)
				}
			}
			if b.Input.Required["lgs"] != "string" || b.Input.Required["work"] != "string" {
				t.Errorf("%s: does not require lgs and work: %v", p, b.Input.Required)
			}
		}
	}
	if runs != 7 {
		t.Errorf("%d workflows run commands", runs)
	}
	data, err := os.ReadFile(filepath.Join(root, "build", "main.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "lgs = input.lgs, work = input.work"); n != 3 {
		t.Errorf("build passes them on at %d of its 3 starts of unit and review runs", n)
	}
}
