package workflows_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// The steps of lgs that the workflows may call. A workflow needs no more of
// lgs than these; a new one is a change of what lgs lets a workflow do.
var steps = []string{
	"assess-check", "assess-read", "assess-write",
	"build-answers", "build-check", "build-clean", "build-commit", "build-draft", "build-follow",
	"build-gives", "build-look", "build-plan", "build-prepare", "build-record", "build-rehearse", "build-say",
	"build-settle", "build-steer", "build-take", "build-unit", "build-write",
	"catch-up-apply", "catch-up-check", "catch-up-read",
	"onboard-apply", "onboard-check", "onboard-read", "onboard-select",
	"repair-apply", "repair-check", "repair-read",
	"review-check", "review-look", "review-scope", "review-settle", "review-sort",
}

var (
	// A script gives lgs the name of the step it is called with, after a
	// prefix of its own for some.
	stepArgs = regexp.MustCompile(`"lgs",\s*"step",\s*(?:"([a-z-]+-)"\s*\.\.\s*)?name\b`)
	// A call of that function: step("key", "name", ...) where the script names
	// the whole step, step("name", ...) where it adds its prefix.
	whole    = regexp.MustCompile(`\bstep\(\s*[^\n]*?,\s*"((?:assess|catch-up|onboard|repair)-[a-z-]+)"`)
	prefixed = regexp.MustCompile(`\bstep\(\s*"([a-z-]+)"`)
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
