package cli

import (
	"testing"

	"github.com/locusipse/legatus/internal/build"
)

// The progress of a repair, a catch-up and 'lgs .' names models as before.
func TestOnlyABuildNamesWhatAModelWorksOn(t *testing.T) {
	for _, workflow := range []string{onboardWork, repairWork, catchUpWork} {
		if views[workflow].Working != nil {
			t.Error(workflow, "names what its models work on")
		}
	}
	if w := views[build.Workflow].Working; w == nil || w("turn-1:plain.clip") != "plain.clip" {
		t.Error("a build does not name its units")
	}
}
