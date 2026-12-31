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
		got := differ().LookedAt(c.a, twoSpecs)
		if fixable(got) != c.code || designed(got) == c.code {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// One about the design of a unit is never made one about its code.
	one := Finding{Units: []string{"clock"}, Blocking: true, Kind: KindDesign}
	if got := one.LookedAt(second{Is: "code", Unit: "clock", Quote: line}, twoSpecs); fixable(got) {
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
			f = f.LookedAt(*a, twoSpecs)
		}
		q := f.Asking("name", "desk", f.AskedAbout(), []string{"LIB-1"})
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
	if q := differ().LookedAt(second{Is: "gap", Options: []string{"Say it."}}, twoSpecs).Asking("n", "p", nil, nil); q.Recommend != links.LeaveDesign {
		t.Error(q.Recommend)
	}
	// Edits are proposed for a conflict alone, and only so many.
	edit := []links.DraftEdit{{Node: "LIB-1", Text: "x"}}
	if q := differ().LookedAt(second{Is: "conflict", Edits: edit}, twoSpecs).Asking("n", "p", nil, nil); len(q.Edits) != 1 {
		t.Error("no edits")
	}
	for _, a := range []second{{Is: "gap", Edits: edit}, {Is: "conflict", Edits: []links.DraftEdit{{Text: long}}}} {
		if q := differ().LookedAt(a, twoSpecs).Asking("n", "p", nil, nil); len(q.Edits) != 0 {
			t.Error(a.Is, "has edits")
		}
	}
}

// A decision counts for a finding about the design of the same units while their
// specs are what they were when it was made, by the name the reviewer gives or as
// the same finding. An open question counts by the specs it was asked at.
func TestWhatAnEarlierDecisionCountsFor(t *testing.T) {
	units := []*Unit{{Unit: "clock", ID: "LIB-clock", Key: "1"}, {Unit: "model", ID: "LIB-model", Key: "2"}}
	type forma struct {
		units []*Unit
		asked []links.Asked
	}
	name := links.AskedName("They differ", "", map[string]string{"clock": "1", "model": "2"})
	of := func(units []*Unit, status, answer string) forma {
		return forma{units, []links.Asked{{ID: "Q-1", Name: name, Kind: links.Question, Status: status, Answer: answer, Units: []string{"LIB-model", "LIB-clock"}}}}
	}
	since := func(r forma, names ...string) forma { r.asked[0].Changed = names; return r }
	down := of(units, "answered", links.LeaveDesign)
	detailed := differ()
	detailed.Detail = "At another place."
	other := differ()
	other.Title = "The hour is another"
	repeats := other
	repeats.Repeats = name
	one := repeats
	one.Units = []string{"clock"}
	code := Finding{Units: []string{"clock"}, Blocking: true, Kind: KindCode, Title: "It breaks a line", Repeats: "clock-of-one"}
	ofOne := forma{units, []links.Asked{{Name: "clock-of-one", Status: "answered", Answer: links.LeaveDesign, Units: []string{"LIB-clock"}}}}
	changed := []*Unit{{Unit: "clock", ID: "LIB-clock", Key: "1"}, {Unit: "model", ID: "LIB-model", Key: "3"}}
	renamed := []*Unit{{Unit: "clock", ID: "LIB-clock", Key: "1"}, {Unit: "tome", ID: "LIB-model", Key: "2"}}
	nowTitled := repeats
	nowTitled.Units = []string{"clock", "tome"}
	also := func(r forma, id string) forma { r.asked[0].Units = append(r.asked[0].Units, id); return r }
	named := func(units []*Unit) forma {
		r := of(units, "rejected", "")
		r.asked[0].Units, r.asked[0].ByName = []string{"LIB-clock"}, []string{"clock", "model"}
		return r
	}
	for why, c := range map[string]struct {
		r      forma
		f      Finding
		blocks bool
		stands string
	}{
		"the same":            {down, differ(), false, standsDown},
		"in other words":      {down, repeats, false, standsDown},
		"the same title":      {down, detailed, true, ""},
		"not said to repeat":  {down, other, true, ""},
		"of one unit only":    {down, one, true, ""},
		"code of the unit":    {ofOne, code, true, ""},
		"a spec that changed": {since(of(changed, "answered", links.LeaveDesign), "LIB-model"), repeats, true, ""},
		// Another change was accepted between the question and its answer.
		"changed before it was decided":    {of(changed, "answered", links.LeaveDesign), repeats, false, standsDown},
		"the same, changed before":         {of(changed, "answered", links.LeaveDesign), differ(), false, standsDown},
		"still open":                       {of(units, "open", ""), repeats, true, standsOpen},
		"open, of other specs":             {since(of(changed, "open", ""), "LIB-model"), repeats, true, ""},
		"renamed":                          {of(renamed, "answered", links.LeaveDesign), nowTitled, false, standsDown},
		"known by its name":                {named(units), repeats, false, standsDown},
		"known by a name that is gone":     {named(renamed), nowTitled, true, ""},
		"also of a unit that is gone":      {also(of(units, "answered", links.LeaveDesign), "LIB-gone"), repeats, true, ""},
		"answered with no option":          {of(units, "answered", ""), repeats, true, standsOpen},
		"decided, not made":                {of(units, "answered", "Say it."), repeats, true, standsDecided},
		"decided after a change, not made": {of(changed, "answered", "Say it."), repeats, true, standsDecided},
	} {
		if got := c.f.Stands(c.r.units, c.r.asked); got.Blocking != c.blocks || got.Standing != c.stands ||
			got.Stands(c.r.units, c.r.asked).Standing != c.stands {
			t.Errorf("%s: %+v", why, got)
		}
	}
}

// What was decided and holds no more is asked by a name of its own: Forma answers
// no question twice.
func TestWhatIsAskedAnewHasAnotherName(t *testing.T) {
	units := []*Unit{{Unit: "clock", ID: "LIB-clock", Key: "1"}, {Unit: "model", ID: "LIB-model", Key: "2"}}
	first := differ().Stands(units, nil)
	old := links.Asked{ID: "Q-1", Name: first.Asked, Status: "rejected", Units: []string{"LIB-clock", "LIB-model"}, Changed: []string{"LIB-model"}}
	next := differ().Stands(units, []links.Asked{old})
	if next.Asked == first.Asked || !next.Blocking || next.Standing != "" {
		t.Fatalf("%+v", next)
	}
	open := links.Asked{ID: "Q-2", Name: next.Asked, Status: "open", Units: old.Units}
	if again := differ().Stands(units, []links.Asked{old, open}); again.Asked != next.Asked || again.Standing != standsOpen {
		t.Errorf("%+v", again)
	}
}

// A unit that a blocking design finding names is not patched, and a finding that
// names none holds back nobody.
func TestWhatIsPatchedBesideADesignFinding(t *testing.T) {
	code := func(unit string) Finding {
		return Finding{Units: []string{unit}, Blocking: true, Kind: KindCode, Title: "wrong in " + unit}
	}
	silent := Finding{Units: []string{"clock"}, Blocking: true, Kind: KindDesign, Title: "silent"}
	none, down, hint := silent, silent, silent
	none.Units, none.About = []string{}, []string{"clock", "model"}
	down.Blocking, down.Standing = false, standsDown
	hint.Blocking = false
	for why, c := range map[string]struct {
		beside Finding
		want   int
	}{
		"of one unit":  {silent, 1},
		"of both":      {differ(), 0},
		"of no unit":   {none, 2},
		"turned down":  {down, 2},
		"not blocking": {hint, 2},
	} {
		o := Owed{Stays: []Finding{code("clock"), c.beside}, Asked: []Finding{code("model")}}
		if got := o.patchable(); len(got) != c.want || o.Patchable() != (c.want > 0) {
			t.Errorf("%s: %+v", why, got)
		}
	}
	v := reviewSaid([]Finding{code("clock"), silent, code("model")}, 3, evidence{})
	if n := strings.Count(strings.Join(v.Lines, "\n"), "It is patched once you have decided what is asked about clock."); n != 1 {
		t.Error(v.Lines)
	}
	// How a finding of merged code leaves is not said of one that a decision
	// settles.
	silent.ID, silent.Asked = "F1", "silent-of-clock"
	mended := code("model")
	mended.ID = "F2"
	v = reviewSaid([]Finding{silent, mended}, 2, evidence{unasked: map[string]string{"F1": "no reviewer", "F2": "no reviewer"}})
	if n := strings.Count(strings.Join(v.Lines, "\n"), "Note: no reviewer."); n != 1 {
		t.Error(v.Lines)
	}
}

// What a review found and did not keep is never forgotten.
func TestACutReviewIsNotReady(t *testing.T) {
	if v := reviewSaid(nil, 0, evidence{cut: 1}); v.Ready || !strings.Contains(v.Why, "1 more blocking finding than are kept") {
		t.Errorf("%+v", v)
	}
}

// What a person decided is told with all else that is owed: a finding that was
// turned down is owed no more, what is open or not followed is, until the units
// and what requires them are merged, and a recorded verdict is said again only
// when something was decided or is to be asked.
func TestWhatIsDecidedInFormaIsOwed(t *testing.T) {
	unit := func(name, key string, waits ...string) *Unit {
		u := &Unit{Unit: name, ID: "LIB-" + name, Key: key, Waits: waits}
		u.Built.State = stateBuilt
		return u
	}
	units := []*Unit{unit("clock", "1"), unit("model", "2"), unit("search", "3", "model")}
	f, g := differ(), differ()
	f.Detail, g.Detail = "one", "two"
	keys := map[string]string{"clock": "1", "model": "2"}
	about := []string{"LIB-clock", "LIB-model"}
	ask := func(f Finding, status, answer string) links.Asked {
		return links.Asked{Name: f.AskedName(keys, nil), Status: status, Answer: answer, Units: about}
	}
	other := links.Asked{Name: "other-00000000-00000000", Status: "open", Units: []string{"LIB-model"}}
	made := links.Asked{Name: "made-00000000-00000000", Status: "answered", Answer: "Say it.", Followed: true, Units: about}
	all := map[string]bool{"clock": true, "model": true, "search": true}
	for why, c := range map[string]struct {
		asked                       []links.Asked
		merged                      map[string]bool
		waits, wasOpen              []string
		stays, down, open, followed int
		changes                     bool
	}{
		"not asked":              {stays: 2, changes: true},
		"both open":              {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", "")}, stays: 2, open: 2},
		"one of two turned down": {asked: []links.Asked{ask(f, "rejected", ""), ask(g, "open", "")}, stays: 1, down: 1, open: 1, changes: true},
		"one decided":            {asked: []links.Asked{ask(f, "answered", "Say it."), ask(g, "open", "")}, stays: 2, open: 1, followed: 1},
		"another open":           {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", ""), other, made}, stays: 2, open: 3},
		"another decided since":  {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", ""), made}, waits: []string{"other-00000000-00000000"}, stays: 2, open: 2, changes: true},
		"another answered since": {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", ""),
			{Name: "other-00000000-00000000", Status: "answered", Answer: "Say it.", Units: []string{"LIB-model"}}},
			waits: []string{"other-00000000-00000000"}, wasOpen: []string{"other-00000000-00000000"}, stays: 2, open: 2, followed: 1, changes: true},
		"another answered then": {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", ""),
			{Name: "other-00000000-00000000", Status: "answered", Answer: "Say it.", Units: []string{"LIB-model"}}},
			waits: []string{"other-00000000-00000000"}, stays: 2, open: 2, followed: 1},
		"merged, but one that requires it": {asked: []links.Asked{ask(f, "open", ""), ask(g, "open", ""), other},
			merged: map[string]bool{"clock": true, "model": true}, stays: 2, open: 3},
		// Forma has the person name another node when a unit is deleted.
		"of what is no unit": {asked: []links.Asked{ask(f, "open", ""), {Name: "gone-00000000-00000000", Status: "answered", Units: []string{"SYS-shelf"}},
			{Name: "gone-00000000-00000001", Status: "answered", Answer: "Say it.", Units: []string{"LIB-clock", "LIB-gone"}},
			{Name: "gone-00000000-00000002", Status: "answered", Answer: links.LeaveDesign, Units: []string{"LIB-gone"}}},
			merged: all, open: 1, followed: 1},
		"all merged": {asked: []links.Asked{ask(f, "open", ""), other}, merged: all, stays: 0},
	} {
		var o Owed
		o.Stays, _ = owedFindings([]Finding{f, g}, keys, units, c.merged, nil, nil)
		o.decided(units, c.merged, c.asked)
		if len(o.Stays) != c.stays || len(o.Down) != c.down || len(o.Open) != c.open || len(o.Unfollowed) != c.followed {
			t.Errorf("%s: %+v", why, o)
		}
		if o.Changes(Recorded{Waits: c.waits, Open: c.wasOpen}) != c.changes {
			t.Errorf("%s: changes is %v", why, !c.changes)
		}
		for _, d := range o.Down {
			if d.Blocking {
				t.Errorf("%s: it blocks: %+v", why, d)
			}
		}
	}
	// The workflow is given a list, never null.
	if (Owed{}).waits() == nil {
		t.Error("nothing that waits is no list")
	}
	code := Owed{Stays: []Finding{{Blocking: true, Kind: KindCode, Units: []string{"clock"}}}}
	if code.Changes(Recorded{}) {
		t.Error("a finding that is patched is not the person's")
	}
	// A unit that was renamed or changed and is not built again takes nothing
	// that is not decided with it: another unit's build would be called ready.
	stale := unit("tome", "9")
	stale.ID, stale.Built.State = "LIB-model", "never"
	var o Owed
	o.decided([]*Unit{unit("clock", "1"), stale}, nil, []links.Asked{{Name: "of-it-00000000-00000000", Status: "answered", Units: []string{"LIB-model"}}})
	if len(o.Open) != 1 {
		t.Errorf("%+v", o)
	}
	// The verdict says once what a finding and a question both are.
	open := besides([]string{"found", "open"}, []Finding{{Blocking: true, Asked: "found"}})
	if v := reviewSaid(nil, 0, evidence{open: open, unfollowed: []string{"answered"}}); v.Ready || !strings.Contains(v.Why, "is not decided (open)") ||
		!strings.Contains(v.Why, "is not made (answered)") {
		t.Errorf("%+v", v)
	}
}

// A finding that names no unit is about all of its review: it leaves when the
// design of one of them changed.
func TestAFindingOfNoUnitLeavesWithTheDesign(t *testing.T) {
	f := Finding{Blocking: true, Kind: KindDesign, Title: "Silent", Units: []string{}, About: []string{"clock"}}
	for key, stays := range map[string]bool{"1": true, "2": false} {
		got, _ := owedFindings([]Finding{f}, map[string]string{"clock": "1"}, []*Unit{{Unit: "clock", Key: key}}, nil, map[string]since{}, nil)
		if (len(got) == 1) != stays {
			t.Errorf("key %s: %+v", key, got)
		}
	}
}
