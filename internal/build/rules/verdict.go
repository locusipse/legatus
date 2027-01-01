package rules

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/textual"
)

// MaxListing is the most bytes of names that are listed.
const MaxListing = 12000

// Named adds name to a list while it has room for it.
func Named(list *[]string, more *int, size *int, limit int, name string) {
	if *size += len(name) + 3; *size > limit {
		*more++
		return
	}
	*list = append(*list, name)
}

// Capped is a list as far as it fits, with how many names it leaves out.
func Capped(list []string) []string {
	out, more, size := []string{}, 0, 0
	for _, name := range list {
		Named(&out, &more, &size, MaxListing, textual.Line(name, MaxEvidenced))
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("and %d more", more))
	}
	return out
}

// Cut is at most n bytes of s, with no half of a character.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + " ..."
}

// Count is n and what it counts.
func Count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}

// A goneUnit is a unit the design no longer has, whose build is on a branch.
type GoneUnit struct {
	Repository string `json:"repository"`
	Unit       string `json:"unit"`
}

// A Verdict is what a review comes to.
type Verdict struct {
	Ready bool     `json:"ready"`
	Why   string   `json:"why"` // why it is not ready
	Lines []string `json:"lines"`
}

// Proof is what a review comes to besides its findings.
type Proof struct {
	NotShown, Failing, Unknown, Unjudged, NotRun, Unowned []string
	Broken                                                []string // units not checked, or failing, with a patched unit they require
	Open, Unfollowed                                      []string // what Forma holds and no finding here is
	Gone                                                  []GoneUnit
	Cut                                                   int               // blocking findings that were found and are not here
	Unasked                                               map[string]string // by finding ID, how one no reviewer is asked of leaves
}

// ReviewSaid words a review of these findings, the blocking first, of which
// the first listed are written out: what keeps the branch from being ready, the
// findings, and what the review was not shown.
func ReviewSaid(findings []Finding, listed int, e Proof) Verdict {
	blocking := 0
	for _, f := range findings {
		if f.Blocking {
			blocking++
		}
	}
	var reasons []string
	if len(e.Failing) > 0 {
		reasons = append(reasons, "an eval does not pass on the final code ("+strings.Join(Capped(e.Failing), ", ")+")")
	}
	if len(e.Unknown) > 0 {
		reasons = append(reasons, "it is not known whether the evals pass on the final code ("+strings.Join(Capped(e.Unknown), ", ")+")")
	}
	if len(e.Broken) > 0 {
		reasons = append(reasons, "a unit that requires a patched one was not checked, or does not pass, with it ("+strings.Join(Capped(e.Broken), ", ")+")")
	}
	if len(e.Open) > 0 {
		reasons = append(reasons, "what was asked in Forma is not decided ("+strings.Join(Capped(e.Open), ", ")+")")
	}
	if len(e.Unfollowed) > 0 {
		reasons = append(reasons, "the change that follows from an answer in Forma is not made ("+strings.Join(Capped(e.Unfollowed), ", ")+")")
	}
	if len(e.NotShown) > 0 {
		reasons = append(reasons, "part of the branch was not shown to the reviewer (named at the end)")
	}
	if e.Cut > 0 {
		reasons = append(reasons, "the review found "+Count(e.Cut, "more blocking finding")+" than are kept, and is made again")
	}
	v := Verdict{Ready: blocking == 0 && len(reasons) == 0}
	switch {
	case v.Ready:
		v.Lines = []string{"Review: no blocking finding."}
	case blocking > 0:
		v.Why = strings.Join(append([]string{Count(blocking, "blocking finding")}, reasons...), "; ")
		v.Lines = []string{"Review: the branch is not ready to merge: " + v.Why + "."}
	default:
		v.Why = "no blocking finding in what it was shown, but " + strings.Join(reasons, "; ")
		v.Lines = []string{"Review: no blocking finding in what it was shown, but the branch is not ready to merge: " + strings.Join(reasons, "; ") + "."}
	}
	head, held := "", Held(findings)
	for _, f := range findings[:listed] {
		now := "Other findings:"
		switch {
		case f.Blocking:
			now = "Blocking:"
		case f.Standing == StandsDown:
			now = "Turned down before, so they block nothing:"
		}
		if now != head {
			head = now
			v.Lines = append(v.Lines, head)
		}
		of := strings.Join(f.Units, ", ")
		var what string
		switch f.Kind {
		case KindCode:
			what = "the code of " + of + " breaks its spec"
		case KindBetween:
			what = "between units: " + of
		default:
			what = "about the design"
			if of != "" {
				what += ": " + of
			}
		}
		v.Lines = append(v.Lines, fmt.Sprintf("- %s (%s)", f.Title, what))
		if f.Detail != "" {
			v.Lines = append(v.Lines, "  "+f.Detail)
		}
		if f.Kind == KindCode {
			v.Lines = append(v.Lines, "  The spec says: "+f.Quote)
		}
		for _, e := range f.Evidence {
			v.Lines = append(v.Lines, "  In "+e.File+": "+e.What)
		}
		if f.Note != "" {
			v.Lines = append(v.Lines, "  Note: "+f.Note+".")
		}
		switch {
		case f.Standing == StandsDown:
			v.Lines = append(v.Lines, "  In Forma: "+f.Asked+": "+f.Said)
		case f.Standing == StandsDecided:
			v.Lines = append(v.Lines, "  Decided in Forma, and the change is not made: "+f.Asked)
		case Designed(f) && f.Asked != "":
			v.Lines = append(v.Lines, "  For you to decide in Forma: "+f.Asked)
		case Fixable(f) && held[f.Units[0]]:
			v.Lines = append(v.Lines, "  It is patched once you have decided what is asked about "+f.Units[0]+".")
		case f.Blocking && e.Unasked[f.ID] != "":
			v.Lines = append(v.Lines, "  Note: "+e.Unasked[f.ID]+".")
		}
	}
	if over := len(findings) - listed; over > 0 {
		v.Lines = append(v.Lines, fmt.Sprintf("%d more findings are not listed.", over))
	}
	if len(e.Unjudged) > 0 {
		v.Lines = append(v.Lines, "These evals are judged, and no judgement of the code as it is stands, as after a patch or a later change "+
			"of what was judged: "+strings.Join(Capped(e.Unjudged), ", ")+". None was found wrong. No command judges them again: "+
			"the judge reads them when their unit is built again, as after a change of its design.")
	}
	if len(e.Unowned) > 0 {
		v.Lines = append(v.Lines, "No build runs these evals, as their nodes are no unit, and none has a result: "+strings.Join(e.Unowned, "; "))
	}
	if len(e.NotRun) > 0 {
		v.Lines = append(v.Lines, "These evals cannot be run, and are not checked: "+strings.Join(Capped(e.NotRun), ", "))
	}
	if len(e.Gone) > 0 {
		var names []string
		for _, u := range e.Gone {
			names = append(names, u.Unit+" ("+u.Repository+")")
		}
		v.Lines = append(v.Lines, "The design no longer has these units, and the branch holds builds of them: "+strings.Join(Capped(names), ", "))
	}
	if len(e.NotShown) > 0 {
		v.Lines = append(v.Lines, "The review was not shown: "+strings.Join(Capped(e.NotShown), ", "))
	}
	return v
}
