package links

import (
	"slices"
	"strings"
	"testing"
)

// A finding of the same units has one name until the spec of one changes, and
// the name says what units it is of.
func TestTheNameOfWhatIsAsked(t *testing.T) {
	now := map[string]string{"a": "1", "b": "2"}
	name := AskedName("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "one", now)
	if !askedName.MatchString(name) || !strings.HasPrefix(name, "the-clock-s-hour-differs-") || len(name) > 58 {
		t.Fatal(name)
	}
	if again := AskedName("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "one", map[string]string{"b": "2", "a": "1"}); again != name {
		t.Error(again, name)
	}
	// Asked at other specs, it says the same.
	later := Asked{Name: AskedName("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "one", map[string]string{"a": "9"})}
	if !later.Says("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "one") || later.Says("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "two") {
		t.Error("the name does not hold its words")
	}
	for why, other := range map[string]string{
		"a changed spec": AskedName("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "one", map[string]string{"a": "1", "b": "3"}),
		"another detail": AskedName("The clock's \"hour\" differs: 0 to 23, or 1 to 12, nobody says", "two", now),
		"another title":  AskedName("The clock's hour differs: 0 to 23, or 1 to 12, nobody says", "one", now),
	} {
		if other == name {
			t.Error(why, "has the same name")
		}
	}
	for _, title := range []string{"", "12 ???", "Ünïcödé", strings.Repeat("long ", 50)} {
		if n := AskedName(title, "", now); !askedName.MatchString(n) {
			t.Errorf("%q of %q", n, title)
		}
	}
}

func TestWhatAnAnswerMeans(t *testing.T) {
	for name, c := range map[string]struct {
		a                                 Asked
		open, down, unfollowed, undecided bool
	}{
		"open":              {Asked{Status: "open"}, true, false, false, false},
		"left as it is":     {Asked{Status: "answered", Answer: LeaveDesign}, false, true, false, false},
		"rejected":          {Asked{Kind: Proposed, Status: "rejected"}, false, true, false, false},
		"accepted":          {Asked{Kind: Proposed, Status: "accepted"}, false, false, false, false},
		"answered":          {Asked{Status: "answered", Answer: "Say so."}, false, false, true, false},
		"answered and made": {Asked{Status: "answered", Answer: "Say so.", Followed: true}, false, false, false, false},
		"with no option":    {Asked{Status: "answered"}, false, false, false, true},
		"no option, cited":  {Asked{Status: "answered", Followed: true}, false, false, false, false},
	} {
		if c.a.Open() != c.open || c.a.TurnedDown() != c.down || c.a.Unfollowed() != c.unfollowed || c.a.Undecided() != c.undecided || c.a.Waits() != (c.open || c.undecided) {
			t.Errorf("%s: open %v, turned down %v, unfollowed %v, undecided %v", name, c.a.Open(), c.a.TurnedDown(), c.a.Unfollowed(), c.a.Undecided())
		}
	}
}

// A change is about more units than those it writes: Forma knows only these, and
// the text of what is asked holds all that the finding names.
func TestTheUnitsOfWhatIsAsked(t *testing.T) {
	units, ids := []string{"shelf.clock", "shelf.model"}, []string{"LIB-1", "LIB-2"}
	lines := append([]string{"Units: shelf.other", ""}, Found("desk", "Specs differ", units, ids)...)
	text := strings.Join(append(lines, "Found at: desk 1", "Units: shelf.other", "Unit IDs: LIB-3"), "\n")
	if names, got := unitsIn(text); !slices.Equal(names, units) || !slices.Equal(got, ids) {
		t.Error(names, got)
	}
	// As it was asked by an earlier lgs.
	if names, got := unitsIn(strings.Replace(text, "Unit IDs: LIB-1, LIB-2\n", "", 1)); !slices.Equal(names, units) || got != nil {
		t.Error(names, got)
	}
	if names, got := unitsIn("Units: shelf.other\nFinding: x\nUnits: shelf.other"); names != nil || got != nil {
		t.Error("read from other text:", names, got)
	}
}
