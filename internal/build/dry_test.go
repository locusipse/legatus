package build

import (
	"encoding/json"
	"slices"
	"testing"
)

// The rehearsal of a build runs its stand-ins and nothing of the person's: each
// bundle's processes become the stand-in's, in the rehearsal's folder.
func TestTheRehearsalOfABuildGivesItsOwnProgram(t *testing.T) {
	t.Parallel()
	const own = `{"capability":"process.exec","limits":{"programs":["/real/lgs"],"worktree":"/real/work","max_output_bytes":1}}`
	type manifest struct {
		Needs []struct {
			Capability string
			Limits     struct {
				Programs []string
				Worktree string
			}
		}
	}
	got, err := granting([]byte(`{"schema_version":2,"needs":[`+own+`,{"capability":"turn.call"}]}`), "/stand-in/lgs", "/stand-in/w", true)
	var b manifest
	if err != nil || json.Unmarshal(got, &b) != nil {
		t.Fatal(err, string(got))
	}
	if len(b.Needs) != 2 || !slices.Equal(b.Needs[0].Limits.Programs, []string{"/stand-in/lgs"}) || b.Needs[0].Limits.Worktree != "/stand-in/w" {
		t.Error(string(got))
	}
	// A bundle that runs no program is left as it is.
	if _, err := granting([]byte(`{"needs":[{"capability":"turn.call"}]}`), "/stand-in/lgs", "/stand-in/w", false); err != nil {
		t.Error(err)
	}
	for name, bundle := range map[string]string{
		"the earlier form":     `{"schema_version":1,"grants":[` + own + `]}`,
		"both":                 `{"needs":[` + own + `],"grants":[` + own + `]}`,
		"no needs":             `{}`,
		"no process.exec":      `{"needs":[{"capability":"turn.call"}]}`,
		"a need with no limit": `{"needs":[{"capability":"process.exec"}]}`,
	} {
		if got, err := granting([]byte(bundle), "/stand-in/lgs", "/stand-in/w", true); err == nil {
			t.Errorf("%s: rehearsed as %s", name, got)
		}
	}
}
