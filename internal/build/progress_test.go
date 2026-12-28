package build

import "testing"

func TestWorkingNamesTheUnitOfATurn(t *testing.T) {
	for key, want := range map[string]string{
		"turn-3:plain.clip":    "plain.clip",
		"turn-1:a:b":           "a:b",
		"turn-2:/patch/search": "patching search",
		"turn-4:/review":       "the review",
		"turn-1:a\x1b[2J\nb":   "a [2J b",
		"turn-1":               "",
		"look-2":               "",
		"stage-1:x":            "",
		"":                     "",
	} {
		if got := Working(key); got != want {
			t.Errorf("%q: %q, not %q", key, got, want)
		}
	}
}
