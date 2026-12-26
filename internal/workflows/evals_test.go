package workflows_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakehost.Env) != "" {
		os.Exit(fakehost.Main())
	}
	os.Exit(m.Run())
}

// replies are what the stand-in answers the evals' turns with.
var replies = fakehost.Replies{
	Repair: map[string][]fakehost.Repair{
		"create_order": {{Items: []string{"place_order"}, Why: "It creates an order from a cart."}},
		"send_fax":     {{Why: "Nothing sends a fax."}},
		"list_orders":  {{Items: []string{"open_orders", "closed_orders"}, Why: "It was split in two."}},
		"cost":         {{Items: []string{"price"}, Why: "It prices a cart."}},
	},
	CatchUp: []fakehost.CatchUp{{Edits: []fakehost.Edit{
		{Node: "core.basket", Manifest: map[string]any{"intent": "shows the price of a basket with its currency"}},
		{Node: "core.totals", Manifest: map[string]any{"intent": "adds prices given in whole euros"}},
	}, Why: "The price changed."}},
	Onboard: map[string][]fakehost.Onboard{
		"billing": {grouping(`{"name":"billing","existing":false,"repositories":["billing"],"why":"It is published on its own."},` +
			`{"name":"notes","existing":false,"repositories":["notes"],"why":"Unrelated."},` +
			`{"name":"shop","existing":false,"repositories":["shop-api","shop-migrations"],"why":"One release tags both."}`)},
		"shop-admin": {grouping(`{"name":"shop","existing":true,"repositories":["shop-admin"],"why":"Released with the shop."},` +
			`{"name":"weather","existing":false,"repositories":["weather"],"why":"Released on its own."}`)},
		"clock": {grouping(`{"name":"clock","existing":false,"repositories":["clock"],"why":"Released on its own."},` +
			`{"name":"ledger","existing":false,"repositories":["ledger"],"why":"Released on its own."}`)},
	},
}

func grouping(projects string) fakehost.Onboard {
	return fakehost.Onboard{Reply: []byte(`{"projects":[` + projects + `],"requires":[]}`)}
}

// The evals beside the model steps replay their recordings with a built
// Centurion. With LGS_RECORD set, they are made again against the stand-in.
func TestEvals(t *testing.T) {
	centurion := os.Getenv("LGS_E2E_CENTURION")
	if centurion == "" {
		t.Skip("set LGS_E2E_CENTURION to a built Centurion")
	}
	for _, name := range []string{"repair-propose", "catch-up-draft", "onboard-propose", "build-unit"} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			args := []string{"--daemon", "never", "--database", filepath.Join(tmp, "unused.db"), "eval", "--out", filepath.Join(tmp, "out")}
			// The replies of a build's turns are not the stand-in's: its cases name
			// the files each must ask for and write.
			if os.Getenv("LGS_RECORD") != "" && name != "build-unit" {
				args = append(args, "--live", "--update", "--max-usd", "1")
			}
			evaluate(t, centurion, tmp, fakehost.Script(t, tmp, replies), append(args, "./"+name))
		})
	}
}

func evaluate(t *testing.T, centurion, home, host string, args []string) {
	t.Helper()
	cmd := exec.Command(centurion, args...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + home, "CENTURION_HOME=" + filepath.Join(home, "centurion"),
		"CENTURION_CLAUDE=" + host, "CENTURION_CODEX=" + host}
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}
