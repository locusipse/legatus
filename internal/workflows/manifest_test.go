package workflows_test

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The workflow that the tests of following a run start.
const paint = "../run/testdata/workflows/paint"

type listed struct {
	ID, Name, Kind, Bundle, Repeats string
}

type need struct {
	Capability string
	Limits     map[string]any
}

type bundle struct {
	dir, script string
	Name        string
	Version     int
	Needs       []need
	Steps       []listed
	Gates       []listed
	Children    []string
}

// bundles reads every workflow by the name a child run is started with.
func bundles(t *testing.T) map[string]bundle {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(root, "*", "bundle.json"))
	if err != nil || len(dirs) == 0 {
		t.Fatal(dirs, err)
	}
	all := map[string]bundle{}
	for _, p := range append(dirs, filepath.Join(paint, "bundle.json")) {
		b := bundle{dir: filepath.Dir(p)}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(p, err)
		}
		script, err := os.ReadFile(filepath.Join(b.dir, "main.lua"))
		if err != nil {
			t.Fatal(err)
		}
		b.script = string(script)
		all["legatus/"+b.Name] = b
	}
	return all
}

// covers is how Centurion matches a listed step to a key: "*" stands for any
// characters, and one that repeats also covers "id-" and anything.
func covers(l listed, key string) bool {
	name := l.ID + l.Name
	match := func(pattern string) bool {
		return regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$").MatchString(key)
	}
	return match(name) || l.Repeats != "" && match(name+"-*")
}

// The calls and the locals of a script whose literal names a step, a child run
// or a gate. Where more is put after the literal, a number stands for it.
var keyed = regexp.MustCompile(`(?:\b(step|draft|propose|reread|workflow\.activity|workflow\.try_activity|workflow\.children|wf\.gate|wf\.ask)\(|` +
	`\blocal (?:key|group) = |\bkey = string\.format\()"([^"]*)"(\s*\.\.)?`)

func TestEveryStepInTheScriptIsListed(t *testing.T) {
	for name, b := range bundles(t) {
		found := 0
		for _, m := range keyed.FindAllStringSubmatch(b.script, -1) {
			call, key := m[1], strings.ReplaceAll(m[2], "%d", "1")
			if m[3] != "" {
				key += "1"
			}
			list := b.Steps
			if call == "wf.gate" || call == "wf.ask" {
				list = b.Gates
			}
			found++
			i := slices.IndexFunc(list, func(l listed) bool { return covers(l, key) })
			if i < 0 {
				t.Errorf("%s: %q is not listed", name, key)
				continue
			}
			if want := map[string]string{"wf.gate": "approval", "wf.ask": "question"}[call]; want != "" && list[i].Kind != want {
				t.Errorf("%s: the gate %q is listed as %s", name, key, list[i].Kind)
			}
		}
		turns := strings.Contains(b.script, "wf.model(")
		if turns && !slices.ContainsFunc(b.Steps, func(l listed) bool { return l.Kind == "model" && covers(l, "phase-0.turn-1") }) {
			t.Errorf("%s: the turns of wf.model are not listed", name)
		}
		if found == 0 && !turns {
			t.Errorf("%s: no step was found in the script", name)
		}
	}
}

var reference = regexp.MustCompile(`"(legatus/[a-z-]+@[0-9]+)"`)

func TestARaisedChildIsNamedByItsParent(t *testing.T) {
	all := bundles(t)
	for name, b := range all {
		var named []string
		for _, m := range reference.FindAllStringSubmatch(b.script, -1) {
			if !slices.Contains(named, m[1]) {
				named = append(named, m[1])
			}
		}
		slices.Sort(named)
		if listed := slices.Sorted(slices.Values(b.Children)); !slices.Equal(named, listed) {
			t.Errorf("%s: the script names %v, the manifest %v", name, named, listed)
		}
		for _, child := range b.Children {
			of, version, _ := strings.Cut(child, "@")
			if got := strconv.Itoa(all[of].Version); got != version {
				t.Errorf("%s: %s is at version %s", name, child, got)
			}
		}
	}
}

// within reports whether what a child states of a limit is inside what its
// parent states: a list is part of the parent's, a number no more than it.
func within(child, parent any) bool {
	switch c := child.(type) {
	case map[string]any:
		p, ok := parent.(map[string]any)
		for key, value := range c {
			ok = ok && within(value, p[key])
		}
		return ok
	case []any:
		p, ok := parent.([]any)
		for _, value := range c {
			ok = ok && slices.ContainsFunc(p, func(of any) bool { return within(value, of) })
		}
		return ok
	case float64:
		p, ok := parent.(float64)
		return ok && c <= p
	}
	return child == parent
}

var (
	wholeList = any(map[string]any{"from_input": "programs"})
	onlyLgs   = any([]any{map[string]any{"from_input": "lgs"}})
)

// A child run holds what its parent holds, and no more.
func TestAParentNeedsWhatItsChildrenNeed(t *testing.T) {
	all := bundles(t)
	for name, b := range all {
		for _, child := range b.Children {
			of, _, _ := strings.Cut(child, "@")
			for _, n := range all[of].Needs {
				i := slices.IndexFunc(b.Needs, func(have need) bool { return have.Capability == n.Capability })
				limits := maps.Clone(n.Limits)
				// lgs is one of the programs a run is started with, so a parent
				// that takes the whole list holds a child's lgs.
				if i >= 0 && reflect.DeepEqual(b.Needs[i].Limits["programs"], wholeList) && reflect.DeepEqual(limits["programs"], onlyLgs) {
					limits["programs"] = wholeList
				}
				if i < 0 || !within(map[string]any(limits), map[string]any(b.Needs[i].Limits)) {
					t.Errorf("%s: its %s does not hold that of %s", name, n.Capability, child)
				}
			}
		}
	}
}

// A code that more is put after is the start of the codes it makes.
var failure = regexp.MustCompile(`\b(?:wf\.fail|fail)\(\s*"([a-z_]+)"(\s*\.\.)?`)

type rehearsal struct {
	Cases []struct{ Name, Ends, Code string }
}

func TestEveryFailureCodeHasACase(t *testing.T) {
	for name, b := range bundles(t) {
		data, err := os.ReadFile(filepath.Join(b.dir, "rehearsal.json"))
		if err != nil {
			t.Fatal(err)
		}
		var r rehearsal
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(name, err)
		}
		for _, c := range r.Cases {
			if c.Ends == "failed" && c.Code == "" {
				t.Errorf("%s: the case %q ends failed with no code", name, c.Name)
			}
		}
		for _, m := range failure.FindAllStringSubmatch(b.script, -1) {
			if !slices.ContainsFunc(r.Cases, func(c struct{ Name, Ends, Code string }) bool {
				return c.Ends == "failed" && (c.Code == m[1] || m[2] != "" && strings.HasPrefix(c.Code, m[1]))
			}) {
				t.Errorf("%s: no case ends failed with %s", name, m[1])
			}
		}
	}
}

// Every case of every workflow ends as it says, uses all it scripts and takes
// only what the manifest lists. Centurion holds each result to the output
// contract. What is listed and no case reaches is logged, and is no failure.
func TestEveryWorkflowRehearses(t *testing.T) {
	centurion := os.Getenv("LGS_E2E_CENTURION")
	if centurion == "" {
		t.Skip("set LGS_E2E_CENTURION to a built Centurion")
	}
	for name, b := range bundles(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			cmd := exec.CommandContext(t.Context(), centurion, "--daemon", "never", "workflow", "rehearse", b.dir)
			cmd.Env = []string{"HOME=" + home, "CENTURION_HOME=" + home, "CENTURION_DATABASE=" + filepath.Join(home, "db"),
				"PATH=/usr/bin:/bin", "TMPDIR=" + home}
			out, err := cmd.Output()
			said := string(out)
			if failed, ok := err.(*exec.ExitError); ok {
				said += string(failed.Stderr)
			}
			if err != nil {
				t.Errorf("%v\n%s", err, said)
			}
			for line := range strings.Lines(said) {
				if strings.HasPrefix(line, "not reached:") {
					t.Log(strings.TrimSpace(line))
				}
			}
		})
	}
}
