package build

import (
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// ReviewName is what the key of a reviewer's turn names in place of a unit. No
// unit can have it: a unit's name can be a file's.
const ReviewName = "/review"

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
	return tool.Line(unit, tool.MaxName)
}
