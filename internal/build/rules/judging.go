package rules

import (
	"maps"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/inquiry"
	"github.com/locusipse/legatus/internal/textual"
)

// How a finding stands that was asked before.
const (
	StandsDown    = "turned down"
	StandsOpen    = "open" // nothing is decided yet
	StandsDecided = "decided"
)

// ChangeOption is the option of a question that no model worded.
const ChangeOption = "Change the design so that it says how this is meant."

// The limits of what a model worded, and of what a patch is given.
const (
	MaxOptions  = 4
	MaxOption   = 300
	MaxQuestion = 600
	MaxDrafted  = 8000 // bytes of the edits of a proposed change
	// MaxPatched is the most findings one patch is given.
	MaxPatched = 10
	// MaxSaid is how much of a builder's reason for making no patch is kept.
	MaxSaid = 600
)

// A Draft is what is asked about a finding, as a model worded it. It is bounded
// here, and only here.
type Draft struct {
	Question  string              `json:"question"`
	Options   []string            `json:"options,omitempty"`
	Recommend string              `json:"recommend,omitempty"`
	Undo      string              `json:"undo"`
	Edits     []inquiry.DraftEdit `json:"edits,omitempty"` // of one change that settles it
	Why       string              `json:"why,omitempty"`
}

// A second is the answer of a second look at the finding with Index.
type Second struct {
	Index     int                 `json:"index"`
	Is        string              `json:"is"` // code, gap or conflict
	Unit      string              `json:"unit"`
	Quote     string              `json:"quote"`
	Plan      string              `json:"plan"`
	Question  string              `json:"question"`
	Options   []string            `json:"options"`
	Recommend int                 `json:"recommend"` // of the options, from 1; 0 leaves the design
	Undo      string              `json:"undo"`
	Edits     []inquiry.DraftEdit `json:"edits"`
	Why       string              `json:"why"`
}

// Draft bounds what a model worded.
func (a Second) Draft(between bool) *Draft {
	d := &Draft{Question: textual.Line(a.Question, MaxQuestion), Undo: a.Undo, Why: textual.Line(a.Why, MaxFound)}
	if !slices.Contains([]string{"cheap", "costly", "one-way"}, d.Undo) {
		d.Undo = "costly"
	}
	for i, o := range a.Options {
		o = textual.Line(o, MaxOption)
		if o == "" || o == inquiry.LeaveDesign || slices.Contains(d.Options, o) || len(d.Options) == MaxOptions {
			continue
		}
		d.Options = append(d.Options, o)
		if a.Recommend == i+1 {
			d.Recommend = o
		}
	}
	if a.Recommend == 0 && len(d.Options) > 0 {
		d.Recommend = inquiry.LeaveDesign
	}
	size := 0
	for _, e := range a.Edits {
		size += len(e.Manifest) + len(e.Text)
	}
	if between && a.Is == "conflict" && size <= MaxDrafted {
		d.Edits = a.Edits
	}
	return d
}

// LookedAt is a finding with what a second look at it answered. Only the code
// of one of its units that breaks a line of that unit's spec makes it one about
// code; two units that each meet their spec are a matter of the design.
func (f Finding) LookedAt(a Second, specs map[string]string) Finding {
	between := f.Kind == KindBetween
	if between && a.Is == KindCode {
		if _, found := Quoted(specs[a.Unit], a.Quote); found && slices.Contains(f.Units, a.Unit) {
			f.Kind, f.Units, f.About = KindCode, []string{a.Unit}, nil
			f.Quote, f.Plan, f.Asked = textual.Line(a.Quote, MaxFound), textual.Line(a.Plan, MaxFound), ""
			return f
		}
		f.Note = "a second look quoted a line that is in the spec of no unit it names"
	}
	f.Draft = a.Draft(between)
	return f
}

// Designed reports whether a finding is for the person to decide: it blocks,
// and is not one that is patched.
func Designed(f Finding) bool { return f.Blocking && !Fixable(f) }

// AskedAbout are the units that a finding is asked about: those it names, or all of
// its review when it names none that is there.
func (f Finding) AskedAbout() []string {
	if len(f.Units) > 0 {
		return f.Units
	}
	return f.About
}

// KeysOf are the keys of the units as they are now.
func KeysOf(units []*Unit, names []string) map[string]string {
	out := map[string]string{}
	for _, u := range units {
		if slices.Contains(names, u.Unit) {
			out[u.Unit] = u.Key
		}
	}
	return out
}

// AskedName is the name a finding is asked by. Two may have one title, so it is
// of all their words. When something of that name was decided and does not hold
// any more, it is asked by another.
func (f Finding) AskedName(keys map[string]string, asked []inquiry.Asked) string {
	keys = maps.Clone(keys)
	name := inquiry.AskedName(f.Title, f.Detail, keys)
	for _, a := range asked {
		if a.Name == name && !a.Waits() {
			keys[""] = a.ID
			name = inquiry.AskedName(f.Title, f.Detail, keys)
		}
	}
	return name
}

// Held are the units that a blocking finding about the design names: they are
// not patched before the person decided, also not for their code. A finding that
// names no unit holds back none.
func Held(findings []Finding) map[string]bool {
	out := map[string]bool{}
	for _, f := range findings {
		if Designed(f) {
			for _, name := range f.Units {
				out[name] = true
			}
		}
	}
	return out
}

// Patchable are the findings that a run may patch while units are held.
func Patchable(findings []Finding, held map[string]bool) (out []Finding) {
	for _, f := range findings {
		if Fixable(f) && !held[f.Units[0]] {
			out = append(out, f)
		}
	}
	return out
}

// Stands says how a finding about the design stands that was asked before: the
// reviewer names what it repeats, or it is the same finding. It counts only for
// the same units, and only while their specs are what they were: when it was
// decided, or, while it is open, when it was asked. A decision about the design
// says nothing of code that breaks it.
func (f Finding) Stands(units []*Unit, asked []inquiry.Asked) Finding {
	if !f.Blocking {
		return f // it may be one that was turned down
	}
	f.Standing = ""
	keys := KeysOf(units, f.AskedAbout())
	if !Designed(f) || len(keys) == 0 {
		return f
	}
	f.Asked = f.AskedName(keys, asked)
	for _, a := range asked {
		if !ofUnits(a, units, keys) || a.Name != f.Repeats && !a.Says(f.Title, f.Detail) {
			continue
		}
		switch {
		case len(a.Changed) > 0:
		case a.TurnedDown():
			f.Blocking, f.Standing, f.Asked, f.Draft = false, StandsDown, a.Name, nil
			if f.Said = textual.Line(a.Notes, MaxSaid); f.Said == "" {
				f.Said = a.Answer
			}
			return f
		case a.Waits():
			f.Standing, f.Asked = StandsOpen, a.Name
		case a.Unfollowed():
			f.Standing, f.Asked = StandsDecided, a.Name
		}
	}
	return f
}

// ofUnits reports whether something was asked about the units with these keys,
// and no other.
func ofUnits(a inquiry.Asked, units []*Unit, keys map[string]string) bool {
	left := len(a.Units) + len(a.ByName)
	for _, u := range units {
		if _, ok := keys[u.Unit]; ok != a.Of(u.ID, u.Unit) {
			return false
		}
		if slices.Contains(a.Units, u.ID) {
			left--
		}
		if slices.Contains(a.ByName, u.Unit) {
			left--
		}
	}
	return left == 0 // else it is also about something that is no unit now
}

// Quotes reports whether a finding between units quotes a line of one's spec.
func (f Finding) Quotes(specs map[string]string) bool {
	return f.Kind == KindBetween && slices.ContainsFunc(f.Units, func(name string) bool {
		_, found := Quoted(specs[name], f.Quote)
		return found
	})
}

// Asking is what is asked in Forma of a finding: the model's words where there
// are some, and always the option that leaves the design as it is.
func (f Finding) Asking(name, project string, names, ids []string) inquiry.Asking {
	d := Draft{Undo: "costly"}
	if f.Draft != nil {
		d = *f.Draft
	}
	if d.Question == "" {
		d.Question = "What is meant here: " + f.Title + "?"
	}
	if len(d.Options) == 0 {
		d.Options, d.Recommend = []string{ChangeOption}, ChangeOption
	}
	options := append(slices.Clone(d.Options), inquiry.LeaveDesign)
	if !slices.Contains(options, d.Recommend) {
		d.Recommend = options[0]
	}
	lines := append([]string{d.Question, ""}, inquiry.Found(project, f.Title, names, ids)...)
	lines = append(lines, "Found at: "+f.At)
	if f.Detail != "" {
		lines = append(lines, "Detail: "+f.Detail)
	}
	for _, e := range f.Evidence {
		lines = append(lines, "In "+e.File+": "+e.What)
	}
	if d.Why != "" {
		lines = append(lines, "", "Why this is asked: "+d.Why)
	}
	return inquiry.Asking{Name: name, Text: strings.Join(lines, "\n") + "\n", About: ids,
		Options: options, Recommend: d.Recommend, Undo: d.Undo, Edits: d.Edits}
}

// Fixable reports whether a finding is one that is patched: it blocks, and it
// is the code of one unit that breaks a line of its spec.
func Fixable(f Finding) bool { return f.Blocking && f.Kind == KindCode && len(f.Units) == 1 }

// Requiring are the built units that are named or require one of those named,
// also through others, and their names.
func Requiring(units []*Unit, names []string) ([]*Unit, map[string]bool) {
	in := map[string]bool{}
	for _, name := range names {
		in[name] = true
	}
	for grew := true; grew; {
		grew = false
		for _, u := range units {
			if !in[u.Unit] && u.Built.Holds() && slices.ContainsFunc(u.Waits, func(w string) bool { return in[w] }) {
				in[u.Unit], grew = true, true
			}
		}
	}
	var out []*Unit
	for _, u := range units {
		if in[u.Unit] {
			out = append(out, u)
		}
	}
	return out, in
}
