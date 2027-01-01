package workflows_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The steps of lgs that the workflows may call. A workflow needs no more of
// lgs than these; a new one is a change of what lgs lets a workflow do.
var steps = []string{
	"assess-check", "assess-read", "assess-write",
	"build-answers", "build-clean", "build-commit", "build-copy", "build-draft", "build-follow",
	"build-gives", "build-look", "build-plan", "build-prepare", "build-record", "build-rehearse", "build-remove",
	"build-results", "build-say", "build-settle", "build-steer", "build-take", "build-unit", "build-write",
	"review-check", "review-look", "review-scope", "review-settle", "review-sort",
}

var (
	// A script gives lgs the name of the step it is called with, after a
	// prefix of its own for some.
	stepArgs = regexp.MustCompile(`"lgs",\s*"step",\s*(?:"([a-z-]+-)"\s*\.\.\s*)?name\b`)
	// A call of that function: step("key", "name", ...) where the script names
	// the whole step, step("name", ...) where it adds its prefix.
	whole    = regexp.MustCompile(`\bstep\(\s*[^\n]*?,\s*"(assess-[a-z-]+)"`)
	prefixed = regexp.MustCompile(`\b(?:step|asked)\(\s*"([a-z-]+)"`)
	// Every command line that starts with lgs.
	anyLgs = regexp.MustCompile(`"lgs",`)
)

func TestWorkflowsCallOnlyTheAgreedSteps(t *testing.T) {
	scripts, err := filepath.Glob(filepath.Join(root, "*", "main.lua"))
	if err != nil || len(scripts) == 0 {
		t.Fatal(scripts, err)
	}
	called := map[string]bool{}
	for _, p := range scripts {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		args := stepArgs.FindAllStringSubmatch(text, -1)
		if n := len(anyLgs.FindAllString(text, -1)); n != len(args) {
			t.Errorf("%s runs lgs in a way this test does not read", p)
		}
		if len(args) == 0 {
			continue
		}
		names, prefix := whole, ""
		if args[0][1] != "" {
			names, prefix = prefixed, args[0][1]
		}
		for _, m := range names.FindAllStringSubmatch(text, -1) {
			called[prefix+m[1]] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(called)) {
		if !slices.Contains(steps, name) {
			t.Errorf("a workflow calls lgs step %s, which is not on the list", name)
		}
	}
	for _, name := range steps {
		if !called[name] {
			t.Errorf("no workflow calls lgs step %s: take it off the list", name)
		}
	}
}

// A run ends for good when two steps have one key, so the number of the next
// step is never set back, whatever the unit before took.
func TestTheNumberOfAStepOnlyGoesUp(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root, "build-unit", "main.lua"))
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`(?m)^.*\bsteps(?:, refused)? = .*$`).FindAllString(string(data), -1)
	if len(set) == 0 {
		t.Fatal("no step number is set")
	}
	for _, line := range set {
		if !strings.Contains(line, "math.max(steps") && !strings.Contains(line, "steps = steps + 1") {
			t.Error("may set the number back:", strings.TrimSpace(line))
		}
	}
}

// The builder of a unit is paid by the time a copy is made, so one that could
// not be made is asked for again, not taken as the unit's failure.
func TestBothWorkflowsAskAgainForACopy(t *testing.T) {
	for _, name := range []string{"build", "build-unit"} {
		data, err := os.ReadFile(filepath.Join(root, name, "main.lua"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `if copy.refused ~= "step" then`) || !strings.Contains(string(data), "if removed.stuck then") ||
			!strings.Contains(string(data), `in git tree " .. of.tree`) {
			t.Error(name)
		}
	}
}

// The two workflows that run a project's commands do it with the same text: a
// bundle holds no file of another, so it is written twice.
func TestBothWorkflowsRunACommandTheSameWay(t *testing.T) {
	var blocks []string
	for _, name := range []string{"build", "build-unit"} {
		data, err := os.ReadFile(filepath.Join(root, name, "main.lua"))
		if err != nil {
			t.Fatal(err)
		}
		var block string
		for _, part := range [][2]string{{"-- A failure is a text of JSON.", "\nend\n"},
			{"local LOST_TRIES", "-- Runs the commands of one eval"},
			{"-- A copy is given only", "\nend\n"}} {
			_, rest, ok := strings.Cut(string(data), part[0])
			text, _, end := strings.Cut(rest, part[1])
			if !ok || !end {
				t.Fatalf("%s: no block from %q", name, part[0])
			}
			block += text
		}
		blocks = append(blocks, block)
	}
	if blocks[0] != blocks[1] {
		t.Error("build and build-unit run a command in different words")
	}
}

// Every command of a project is run once by its step: without the option a step
// whose daemon died runs again in the folder where the first may still work.
func TestAProjectsCommandIsTriedOnce(t *testing.T) {
	scripts, err := filepath.Glob(filepath.Join(root, "*", "main.lua"))
	if err != nil {
		t.Fatal(err)
	}
	commands := map[string]int{}
	for _, p := range scripts {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Split(string(data), `"centurion.check@1"`)[1:]
		// Every command of a copy runs in the folder that its removal locks.
		if strings.Contains(string(data), "run_command(") && !strings.Contains(string(data), "run_command(c, copy.cwd)") {
			t.Errorf("%s runs a command beside the top folder of its copy", p)
		}
		for _, call := range calls {
			// The call ends where its answer is first looked at.
			call, _, ok := strings.Cut(call, "answered == nil")
			if !ok || stepArgs.MatchString(call) {
				continue
			}
			commands[filepath.Base(filepath.Dir(p))]++
			if !strings.Contains(call, "retry = { max_attempts = 1 }") {
				t.Errorf("%s runs a command that may be tried twice", p)
			}
			if !strings.Contains(call, "cwd = cwd,") {
				t.Errorf("%s runs a command in another folder than its copy", p)
			}
			if !strings.Contains(call, "hold_folder = true") {
				t.Errorf("%s runs a command that does not hold its copy", p)
			}
		}
	}
	if !maps.Equal(commands, map[string]int{"build": 1, "build-unit": 1}) {
		t.Error("the calls that run a project's command:", commands)
	}
}
