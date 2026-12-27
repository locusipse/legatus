package build

import (
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/links"
)

var twoSpecs = map[string]string{"clock": "# clock\n\n- The hour is given from 0 to 23.\n", "model": "# model\n\n- A day is kept with each book.\n"}

func differ() Finding {
	return Finding{Units: []string{"clock", "model"}, Blocking: true, Kind: KindBetween, Title: "They differ"}
}

// Only a line of the spec of the unit it names makes a finding between units one
// that is patched.
func TestWhatASecondLookMakesOfAFinding(t *testing.T) {
	const line = "The hour is given from 0 to 23."
	for name, c := range map[string]struct {
		a    second
		code bool
	}{
		"its line":              {second{Is: "code", Unit: "clock", Quote: line}, true},
		"a line of the other":   {second{Is: "code", Unit: "model", Quote: line}, false},
		"a line of no spec":     {second{Is: "code", Unit: "clock", Quote: "The hour is given from 1 to 12."}, false},
		"no line":               {second{Is: "code", Unit: "clock"}, false},
		"a unit not named":      {second{Is: "code", Unit: "search", Quote: line}, false},
		"a gap with a line":     {second{Is: "gap", Unit: "clock", Quote: line}, false},
		"a conflict":            {second{Is: "conflict"}, false},
		"an answer of no shape": {second{}, false},
	} {
		got := differ().lookedAt(c.a, twoSpecs)
		if fixable(got) != c.code || designed(got) == c.code {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// One about the design of a unit is never made one about its code.
	one := Finding{Units: []string{"clock"}, Blocking: true, Kind: KindDesign}
	if got := one.lookedAt(second{Is: "code", Unit: "clock", Quote: line}, twoSpecs); fixable(got) {
		t.Errorf("%+v", got)
	}
}

// Whatever the model worded, a question has the option that leaves the design,
// once and by code, a recommendation that is an option, and bounded text.
func TestWhatIsAskedOfAFinding(t *testing.T) {
	long := strings.Repeat("word ", 5000)
	for name, a := range map[string]*second{
		"no answer":  nil,
		"an empty":   {},
		"its own":    {Is: "gap", Options: []string{links.LeaveDesign, "Say it.", "Say it."}, Recommend: 2, Undo: "cheap"},
		"to leave":   {Is: "gap", Options: []string{"Say it."}, Recommend: 0},
		"none there": {Is: "gap", Options: []string{"Say it."}, Recommend: 9, Undo: "never"},
		"too much":   {Is: "gap", Question: long, Options: []string{long, long + "2", "a", "b", "c", "d", "e"}, Recommend: 1, Why: long},
	} {
		f := differ()
		f.At = "desk 0123456789ab"
		if a != nil {
			f = f.lookedAt(*a, twoSpecs)
		}
		q := f.asking("name", "desk", []string{"LIB-1"})
		if n := len(slices.DeleteFunc(slices.Clone(q.Options), func(o string) bool { return o != links.LeaveDesign })); n != 1 || len(q.Options) < 2 || len(q.Options) > maxOptions+1 {
			t.Errorf("%s: %q", name, q.Options)
		}
		if !slices.Contains(q.Options, q.Recommend) || !slices.Contains([]string{"cheap", "costly", "one-way"}, q.Undo) {
			t.Errorf("%s: recommends %q, undo %q", name, q.Recommend, q.Undo)
		}
		if len(q.Text) > 6000 {
			t.Errorf("%s: %d bytes", name, len(q.Text))
		}
		for _, want := range []string{"They differ", "clock, model", "desk 0123456789ab"} {
			if !strings.Contains(q.Text, want) {
				t.Errorf("%s: no %q in %s", name, want, q.Text)
			}
		}
	}
	if q := differ().lookedAt(second{Is: "gap", Options: []string{"Say it."}}, twoSpecs).asking("n", "p", nil); q.Recommend != links.LeaveDesign {
		t.Error(q.Recommend)
	}
	// Edits are proposed for a conflict alone, and only so many.
	edit := []links.DraftEdit{{Node: "LIB-1", Text: "x"}}
	if q := differ().lookedAt(second{Is: "conflict", Edits: edit}, twoSpecs).asking("n", "p", nil); len(q.Edits) != 1 {
		t.Error("no edits")
	}
	for _, a := range []second{{Is: "gap", Edits: edit}, {Is: "conflict", Edits: []links.DraftEdit{{Text: long}}}} {
		if q := differ().lookedAt(a, twoSpecs).asking("n", "p", nil); len(q.Edits) != 0 {
			t.Error(a.Is, "has edits")
		}
	}
}

// A decision counts for a finding about the same units with the specs they had
// when it was asked, by the name the reviewer gives or as the same finding.
func TestWhatAnEarlierDecisionCountsFor(t *testing.T) {
	units := []*Unit{{Unit: "clock", Key: "1"}, {Unit: "model", Key: "2"}}
	of := func(units []*Unit, status, answer string) *reviewing {
		name := links.AskedName("They differ", map[string]string{"clock": "1", "model": "2"})
		return &reviewing{a: Answer{Units: units}, units: units, asked: []links.Asked{{Name: name, Kind: links.Question, Status: status, Answer: answer}}}
	}
	down := of(units, "answered", links.LeaveDesign)
	name := down.asked[0].Name
	other := differ()
	other.Title = "The hour is another"
	repeats := other
	repeats.Repeats = name
	one := repeats
	one.Units = []string{"clock"}
	changed := []*Unit{{Unit: "clock", Key: "1"}, {Unit: "model", Key: "3"}}
	for why, c := range map[string]struct {
		r      *reviewing
		f      Finding
		blocks bool
		stands string
	}{
		"the same":            {down, differ(), false, standsDown},
		"in other words":      {down, repeats, false, standsDown},
		"not said to repeat":  {down, other, true, ""},
		"of one unit only":    {down, one, true, ""},
		"a spec that changed": {of(changed, "answered", links.LeaveDesign), repeats, true, ""},
		"still open":          {of(units, "open", ""), repeats, true, standsOpen},
		"decided, not made":   {of(units, "answered", "Say it."), repeats, true, standsDecided},
	} {
		if got := c.r.stands(c.f); got.Blocking != c.blocks || got.Standing != c.stands {
			t.Errorf("%s: %+v", why, got)
		}
	}
}

// Something is left to do about a recorded review when a finding of the person's
// was not asked, or was turned down since.
func TestWhenARecordedReviewIsSaidAgain(t *testing.T) {
	f := differ()
	f.Asked = "it"
	r := Recorded{Findings: []Finding{f}}
	for why, c := range map[string]struct {
		asked []links.Asked
		want  bool
	}{
		"not asked":   {nil, true},
		"open":        {[]links.Asked{{Name: "it", Status: "open"}}, false},
		"turned down": {[]links.Asked{{Name: "it", Status: "rejected"}}, true},
	} {
		if r.Steers(c.asked) != c.want {
			t.Error(why)
		}
	}
	if (Recorded{Findings: []Finding{{Blocking: true, Kind: KindCode, Units: []string{"clock"}}}}).Steers(nil) {
		t.Error("a finding that is patched is not the person's")
	}
}
