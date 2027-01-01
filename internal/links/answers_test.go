package links

import (
	"encoding/json"
	"strings"
	"testing"
)

// Names that differ in a dot and a dash alone give decisions of two names.
func TestTwoDecisionsHaveTwoNames(t *testing.T) {
	a := Answers{Questions: []Asked{
		{ID: "Q-00000000-0000-7000-8000-000000000001", Name: "shelf.choice-0", Answer: "Yes."},
		{ID: "Q-00000000-0000-7000-8000-000000000002", Name: "shelf-choice-0", Answer: "Yes."},
	}}
	_, edits, _ := a.decisions("PROD-1")
	one, two := edits[0].Manifest["name"], edits[1].Manifest["name"]
	if one == two || !strings.HasPrefix(one.(string), "shelf-choice-0-") || strings.Contains(one.(string), ".") {
		t.Fatal(one, two)
	}
}

// A draft of up to five answers is named as it was before there could be more
// left over, so that one a build already waits on is still known.
func TestNoAnswerLeftChangesNoDigest(t *testing.T) {
	data, err := json.Marshal(Answers{})
	if err != nil || strings.Contains(string(data), `"more"`) {
		t.Fatal(string(data), err)
	}
}
