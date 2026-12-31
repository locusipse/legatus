package rules

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/locusipse/legatus/internal/textual"
)

// The kinds of findings.
const (
	KindCode    = "code"    // the code of one unit breaks a line of its spec
	KindDesign  = "design"  // about the design
	KindBetween = "between" // between units, and undecided
)

// The limits of a finding.
const (
	MaxTitle     = 200
	MaxFound     = 1500
	MaxEvidence  = 6
	MaxEvidenced = 300
	// A quote with fewer letters and digits is in any spec by chance, and does
	// not count.
	MinQuote = 12
)

// The kinds of a finding.
// Evidence is what shows a finding.
type Evidence struct {
	File string `json:"file"`
	What string `json:"what"`
}

// A Finding is one finding of a reviewer. Kind and Note are decided here, not
// by the reviewer.
type Finding struct {
	ID       string     `json:"id,omitempty"` // by which a later reviewer names it
	Units    []string   `json:"units"`
	Blocking bool       `json:"blocking"`
	Title    string     `json:"title"`
	Detail   string     `json:"detail"`
	Evidence []Evidence `json:"evidence"`
	Quote    string     `json:"quote"`
	Plan     string     `json:"plan,omitempty"` // of the patch, as the reviewer has it
	Kind     string     `json:"kind,omitempty"`
	Note     string     `json:"note,omitempty"`
	Left     string     `json:"left,omitempty"` // why a patch of it was not made, when one was tried
	// Repeats is the name of what was asked before that the reviewer says it is.
	Repeats string `json:"repeats,omitempty"`
	// Of one that a person decides: how it stands when it was asked before, what
	// the person said when it was turned down, the name it is asked by, the
	// commits it was found at, what is asked, and the units when it names none.
	Standing string   `json:"standing,omitempty"`
	Said     string   `json:"said,omitempty"`
	Asked    string   `json:"asked,omitempty"`
	At       string   `json:"at,omitempty"`
	Draft    *Draft   `json:"draft,omitempty"`
	About    []string `json:"about,omitempty"`
}

// Same reports whether two findings are one: the same words of the same units.
func (f Finding) Same(g Finding) bool {
	sorted := func(units []string) []string { s := slices.Clone(units); slices.Sort(s); return s }
	return f.Title == g.Title && f.Detail == g.Detail && slices.Equal(sorted(f.Units), sorted(g.Units))
}

// spaced is a text with every run of white space as one space.
func spaced(s string) string { return strings.Join(strings.Fields(s), " ") }

func WordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// passages are the lines a quote can be of: each paragraph, list item and row
// of a table of a spec, as one line. Headings, fences and the rulings of tables
// are none.
func passages(spec string) []string {
	var out []string
	var current []string
	end := func() {
		if len(current) > 0 {
			out, current = append(out, spaced(strings.Join(current, " "))), nil
		}
	}
	for _, line := range strings.Split(spec, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "#") || strings.HasPrefix(t, "```") || !strings.ContainsFunc(t, WordRune):
			end()
		case strings.HasPrefix(t, "|"):
			end()
			out = append(out, spaced(t))
		default:
			if listed(t) {
				end()
			}
			current = append(current, t)
		}
	}
	end()
	return out
}

// listed says whether a line starts an item of a list.
func listed(t string) bool {
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "+ ") {
		return true
	}
	rest := strings.TrimLeft(t, "0123456789")
	return len(rest) < len(t) && (strings.HasPrefix(rest, ". ") || strings.HasPrefix(rest, ") "))
}

// wholly says whether quote is in passage with no word of it cut at an end.
func wholly(passage, quote string) bool {
	first, _ := utf8.DecodeRuneInString(quote)
	last, _ := utf8.DecodeLastRuneInString(quote)
	for from := 0; ; from++ {
		i := strings.Index(passage[from:], quote)
		if i < 0 {
			return false
		}
		from += i
		before, _ := utf8.DecodeLastRuneInString(passage[:from])
		after, _ := utf8.DecodeRuneInString(passage[from+len(quote):])
		if !(WordRune(first) && WordRune(before)) && !(WordRune(last) && WordRune(after)) {
			return true
		}
	}
}

// Quoted says whether a quote is long enough to count, and whether it is words
// of one passage of the spec, as it is or without the marks around it.
func Quoted(spec, quote string) (long, found bool) {
	forms := []string{spaced(quote)}
	for _, marks := range [][2]string{{`"`, `"`}, {"'", "'"}, {"`", "`"}, {"“", "”"}, {"‘", "’"}} {
		if q := forms[0]; len(q) >= len(marks[0])+len(marks[1]) && strings.HasPrefix(q, marks[0]) && strings.HasSuffix(q, marks[1]) {
			forms = append(forms, strings.TrimSpace(q[len(marks[0]):len(q)-len(marks[1])]))
			break
		}
	}
	in := passages(spec)
	for _, q := range forms {
		n := 0
		for _, r := range q {
			if WordRune(r) {
				n++
			}
		}
		if n < MinQuote {
			continue
		}
		long = true
		if slices.ContainsFunc(in, func(p string) bool { return wholly(p, q) }) {
			return true, true
		}
	}
	return long, false
}

// Judged says what a finding is, by the specs of the units of the review.
func Judged(f Finding, specs map[string]string) Finding {
	line := func(s string, n int) string { return textual.Line(s, n) }
	units, unknown := []string{}, []string{}
	for _, name := range f.Units {
		switch _, ok := specs[name]; {
		case slices.Contains(units, name):
		case ok:
			units = append(units, name)
		default:
			unknown = append(unknown, line(name, textual.MaxName))
		}
	}
	out := Finding{Units: units, Blocking: f.Blocking, Title: line(f.Title, MaxTitle), Detail: line(f.Detail, MaxFound),
		Evidence: []Evidence{}, Quote: line(f.Quote, MaxFound),
		Plan: line(f.Plan, MaxFound), Kind: KindDesign, Repeats: line(f.Repeats, textual.MaxName)}
	for i, e := range f.Evidence {
		if i < MaxEvidence {
			out.Evidence = append(out.Evidence, Evidence{line(e.File, MaxEvidenced), line(e.What, MaxEvidenced)})
		}
	}
	switch {
	case len(unknown) > 0:
		out.Note = "it names " + strings.Join(unknown, ", ") + ", which this review holds no unit of"
	case len(units) > 1:
		out.Kind = KindBetween
	case len(units) == 1:
		switch long, found := Quoted(specs[units[0]], f.Quote); {
		case found:
			out.Kind = KindCode
		case long:
			out.Note = "the quoted line is not in the spec of " + units[0]
		}
	}
	return out
}
