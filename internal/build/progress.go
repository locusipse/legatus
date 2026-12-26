package build

import (
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// Working names the unit a model turn of a build is for, by the step key of
// its run, "turn-<n>:<unit>" (workflows/build-unit); "" for any other key.
func Working(key string) string {
	turn, unit, ok := strings.Cut(key, ":")
	if !ok || !strings.HasPrefix(turn, "turn-") {
		return ""
	}
	return tool.Line(unit, tool.MaxName)
}
