package build

import (
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// ReviewName is what the key of a reviewer's turn names in place of a unit. No
// unit can have it: a unit's name can be a file's.
const ReviewName = "/review"

// PatchName starts what the key of a turn that fixes names: "/patch/<unit>".
const PatchName = "/patch/"

// Command names the command an activity of a build runs, by its step key,
// "run-<n>:<what>" (workflows/build, workflows/build-unit); "" for any other.
func Command(key string) string {
	step, what, ok := strings.Cut(key, ":")
	if !ok || !strings.HasPrefix(step, "run-") {
		return ""
	}
	return strings.TrimSpace(what)
}

// Working names the unit a model turn of a build is for, by the step key of
// its run, "turn-<n>:<unit>" (workflows/build-unit), or "the review" for a
// reviewer's (workflows/review); "" for any other key.
func Working(key string) string {
	turn, unit, ok := strings.Cut(key, ":")
	if !ok || !strings.HasPrefix(turn, "turn-") {
		return ""
	}
	if unit == ReviewName {
		return "the review"
	}
	if patched, ok := strings.CutPrefix(unit, PatchName); ok {
		return "patching " + tool.Line(patched, tool.MaxName)
	}
	return tool.Line(unit, tool.MaxName)
}
