package workflows_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	// The builder of the model reads before it writes.
	Reads: map[string][]string{"model": {"README.md"}},
	Patch: map[string]map[string]string{"search": {"search.txt": "find\n"}},
	Gives: map[string]string{"search": "yes", "model": "no"},
	// The reviewer opens a file, then finds a line of a spec broken.
	Review: []fakehost.Review{
		{Read: []map[string]string{{"repository": "desk", "path": "README.md"}}},
		{Findings: []map[string]any{{"units": []string{"model"}, "blocking": true, "title": "A book can be lost",
			"detail": "The file says so.", "evidence": []any{map[string]any{"file": "model.txt", "what": "its line"}},
			"quote": "A book is never lost.", "plan": "Keep the book in model.txt."}}},
	},
	Second: map[string][]fakehost.Second{
		"The hours differ": {{Is: "code", Unit: "clock", Quote: "The hour is given from 0 to 23.", Plan: "Give 0 to 23 in clock.txt.", Undo: "cheap"}},
		"No unit gives the day": {{Is: "conflict", Question: "Does the clock tell the day?", Options: []string{"The clock tells the day too."}, Recommend: 1,
			Undo: "cheap", Edits: []fakehost.Edit{{Node: "clock", Manifest: map[string]any{"intent": "tells the day and the hour"}}}, Why: "The model needs it."}},
		"What a lost book is": {{Is: "gap", Question: "When does a book count as lost?", Options: []string{"After a year."}, Recommend: 1, Undo: "costly", Why: "Nothing says so."}},
	},
	Answers: []fakehost.CatchUp{{Edits: []fakehost.Edit{{Node: "model", Manifest: map[string]any{"intent": "keeps books, and calls one lost after a year"}}},
		Why: "It says what was answered."}},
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
	Assess: map[string][]fakehost.Assess{
		"engine": {{Commands: []map[string]any{{"argv": []string{"make", "asan"}, "heavy": true, "timeout_seconds": 3300},
			{"argv": []string{"make", "check"}, "heavy": false, "timeout_seconds": 0}}, Why: "The sanitizer run builds everything."}},
		"notes": {{Commands: []map[string]any{{"argv": []string{"go", "test"}, "heavy": false, "timeout_seconds": 0}}, Why: "A small module."}},
	},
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

// evalled are the workflows with an eval beside their model steps.
var evalled = []string{"repair-propose", "catch-up-draft", "onboard-propose", "assess-draft", "build-unit", "review", "build-draft"}

// unrecorded says that an eval has no recordings, or "".
func unrecorded(folder string) string {
	if _, err := os.Stat(filepath.Join(folder, "testdata", "main_eval", "recordings.jsonl")); err == nil {
		return ""
	}
	return "MISSING RECORDINGS: the eval of " + filepath.Base(folder) + " cannot be replayed and checks nothing; " +
		"record it with LGS_RECORD=1 and LGS_E2E_CENTURION set (docs: AGENTS.md)"
}

// A skip that says which are missing, shown with -v. With a built Centurion,
// TestEvals fails for each.
func TestEveryEvalHasRecordings(t *testing.T) {
	if unrecorded(t.TempDir()) == "" {
		t.Fatal("a folder with no recordings is not said to have none")
	}
	var missing []string
	for _, name := range evalled {
		if why := unrecorded(filepath.Join(root, name)); why != "" {
			missing = append(missing, why)
		}
	}
	if len(missing) > 0 {
		t.Skip(strings.Join(missing, "\n"))
	}
}

// The evals beside the model steps replay their recordings with a built
// Centurion. With LGS_RECORD set, they are made again against the stand-in.
func TestEvals(t *testing.T) {
	centurion := os.Getenv("LGS_E2E_CENTURION")
	if centurion == "" {
		t.Skip("set LGS_E2E_CENTURION to a built Centurion")
	}
	for _, name := range evalled {
		t.Run(name, func(t *testing.T) {
			if why := unrecorded(filepath.Join(root, name)); why != "" && os.Getenv("LGS_RECORD") == "" {
				t.Fatal(why)
			}
			tmp := t.TempDir()
			args := []string{"--daemon", "never", "--database", filepath.Join(tmp, "unused.db"), "eval", "--out", filepath.Join(tmp, "out")}
			if os.Getenv("LGS_RECORD") != "" {
				args = append(args, "--live", "--update", "--max-usd", "1")
			}
			evaluate(t, centurion, tmp, fakehost.Script(t, tmp, replies), append(args, "./"+name))
		})
	}
}

// evalList is what the evals' grants name of the machine, listed in the test's
// own Centurion home: a test has no person to be asked.
const evalList = "[grant_folder.\"evals\"]\npath = %q\n\n[grant_program.\"evals\"]\npath = %q\n"

// command is centurion in a home of its own, with host as the model's.
func command(t *testing.T, centurion, home, host string, args []string) *exec.Cmd {
	t.Helper()
	var paths []any
	for _, p := range []string{"/var/empty", "/usr/bin/false"} {
		to, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, to)
	}
	if err := os.MkdirAll(filepath.Join(home, "centurion"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "centurion", "config.toml"), fmt.Appendf(nil, evalList, paths...), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(centurion, args...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + home, "CENTURION_HOME=" + filepath.Join(home, "centurion"),
		"CENTURION_CLAUDE=" + host, "CENTURION_CODEX=" + host}
	return cmd
}

func evaluate(t *testing.T, centurion, home, host string, args []string) {
	t.Helper()
	out, err := command(t, centurion, home, host, args).CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}

// Each check of the turn's eval fails a reply that has its fault.
func TestTheChecksOfABuildsTurnsFailAFaultyReply(t *testing.T) {
	centurion := os.Getenv("LGS_E2E_CENTURION")
	if centurion == "" {
		t.Skip("set LGS_E2E_CENTURION to a built Centurion")
	}
	faulty := fakehost.Replies{
		// A file there is not, and a file outside the repository.
		Reads: map[string][]string{"model": {"nothing.txt"}},
		Build: map[string]map[string]string{"search": {"../search.txt": "x\n"}},
		// The judge's replies have no eval to speak of.
		NoVerdicts: true,
	}
	tmp := t.TempDir()
	out := filepath.Join(tmp, "out")
	cmd := command(t, centurion, tmp, fakehost.Script(t, tmp, faulty), []string{"--daemon", "never", "--database", filepath.Join(tmp, "unused.db"),
		"eval", "--out", out, "--live", "--max-usd", "6", "./build-unit"})
	said, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("faulty replies passed:\n%s", said)
	}
	data, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err, string(said))
	}
	var report struct {
		Evals []struct {
			Cases []struct {
				Name   string `json:"name"`
				Scores []struct {
					Name string `json:"name"`
					Met  bool   `json:"met"`
				} `json:"scores"`
			} `json:"cases"`
		} `json:"evals"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	missed := map[string]bool{}
	for _, e := range report.Evals {
		for _, c := range e.Cases {
			for _, s := range c.Scores {
				if !s.Met {
					missed[c.Name+" "+s.Name] = true
				}
			}
		}
	}
	for _, want := range []string{"build-reads reads_what_is_there", "build-repairs writes_inside", "judge-passes a_verdict_for_each_eval"} {
		if !missed[want] {
			t.Error("not missed:", want, missed, string(said))
		}
	}
}
