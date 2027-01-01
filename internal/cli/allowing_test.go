package cli

import (
	"strings"
	"testing"
)

// A program is allowed for every project, a script of a repository for the
// project it was asked of, and the note before a build says each.
func TestWhatIsAllowedIsSaidForEachKind(t *testing.T) {
	said := allowing("desk", []string{"/usr/bin/make", "PRJ-1/desk:./scripts/check"})
	for _, want := range []string{
		"a program such as make for every project",
		"a script of a repository for this project only",
		"'lgs centurion grant remove <label>'",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in %s", want, said)
		}
	}
	if strings.Contains(said, "another project that names") {
		t.Error(said)
	}
}
