//go:build darwin || linux

package handoff

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The dry run of a later build of a plan, with forma's own workflows on a
// real centurion: what its units require from an earlier build counts as
// built.
func TestDryRunOfALaterBuildWithTheRealPrograms(t *testing.T) {
	tools := Tools{Forma: os.Getenv("LGTS_E2E_FORMA"), Centurion: os.Getenv("LGTS_E2E_CENTURION")}
	if tools.Forma == "" || tools.Centurion == "" {
		t.Skip("set LGTS_E2E_CENTURION and LGTS_E2E_FORMA to built programs")
	}
	tools.Self = filepath.Join(t.TempDir(), "lgts")
	build := exec.Command("go", "build", "-o", tools.Self, "./cmd/lgts")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	unit := func(raw string) *Unit {
		u := &Unit{raw: json.RawMessage(raw)}
		if err := json.Unmarshal(u.raw, u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	// page requires store, which an earlier build builds.
	page := unit(`{"unit":"page","id":"ID-page","repository":"web","waits":["store"],"after":[],"evals":[{"id":"e1","method":"judge"}]}`)
	side := unit(`{"unit":"side","id":"ID-side","repository":"web","waits":[],"after":[],"evals":[]}`)
	b := Build{Node: "ID-page", Units: []string{"page", "side"}, MaxUSD: 10, waves: [][]*Unit{{side}, {page}}, plan: Answer{raw: map[string]json.RawMessage{
		"project": []byte(`"PRJ-1"`), "name": []byte(`"desk"`), "graph": []byte(`"g"`), "branch": []byte(`"forma/build-2"`),
		"repositories": []byte(`[{"name":"web","path":"/nowhere","base":"b"}]`), "reasons": []byte(`{}`), "summary": []byte(`"s"`),
	}}}
	p := Plan{Graph: "g"}
	p.Project.ID = "PRJ-1"
	if tried := tools.dry(p, b); !tried.OK || tried.Waves != 2 {
		t.Fatalf("%+v", tried)
	}
	// A limit too small to start a wave is found before anything is paid.
	b.MaxUSD = 0.05
	b.waves = [][]*Unit{{side, unit(`{"unit":"other","id":"ID-other","repository":"web","waits":[],"after":[],"evals":[]}`)}}
	b.Units = []string{"side", "other"}
	if tried := tools.dry(p, b); tried.OK {
		t.Fatalf("%+v", tried)
	}
}
