// Package inquiry is what `lgs build` asks a person in Forma of a finding about
// the design, as data: its name, its words and how it stands. Package links
// reads it from Forma and writes it there.
package inquiry

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/textual"
)

// LeaveDesign is the option of every question of lgs that turns the finding
// down. A question is known as one of lgs by its name and this option.
const LeaveDesign = "Leave the design as it is: the finding is turned down."

// NameForm is the name of a question or proposal of lgs: words, the digest of
// the units it is about as they were, and the digest of the finding.
var NameForm = regexp.MustCompile(`^[a-z][a-z0-9-]*-[0-9a-f]{8}-[0-9a-f]{8}$`)

// AskedName names what is asked of a finding of units, whose keys Forma gives.
// The same finding of the same units has one name, until the spec of one of
// them changes.
func AskedName(title, detail string, keys map[string]string) string {
	const most = 40
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9' && b.Len() > 0:
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() == most {
			break
		}
	}
	words := strings.Trim(b.String(), "-")
	if words == "" {
		words = "finding"
	}
	return words + "-" + UnitsDigest(keys) + "-" + words8(title, detail)
}

// words8 names the words of a finding.
func words8(title, detail string) string { return textual.Digest([]string{title, detail})[:8] }

// UnitsDigest names units as they are now, by the key Forma gives each.
func UnitsDigest(keys map[string]string) string { return textual.Digest(keys)[:8] }

// An Asked is a question or a proposal of lgs, as Forma holds it.
type Asked struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"` // question or proposal
	Status    string   `json:"status"`
	Text      string   `json:"text"`
	Options   []string `json:"options"`
	Recommend string   `json:"recommend"`
	Answer    string   `json:"answer"`
	Notes     string   `json:"notes"`
	About     []string `json:"about"` // the names of the units of its finding, to show
	Nodes     []string `json:"nodes"` // the IDs of what Forma says it is about: for a change, only what it writes
	// Units are the IDs of the units of its finding, which a rename leaves as
	// they are. ByName are those of which only the name is known.
	Units  []string `json:"units"`
	ByName []string `json:"by_name"`
	// Followed is of an answered question: a decision cites it, so the change
	// that follows from the answer is made.
	Followed bool `json:"followed"`
	// Changed are the units of its finding whose specs say something else now than
	// when it was decided, or asked while it is open. Only Decided fills it in.
	Changed []string `json:"changed"`
}

// The kinds.
const (
	Question = "question"
	Proposed = "proposal"
)

// Open reports whether the person has not decided.
func (a Asked) Open() bool { return a.Status == "open" }

// TurnedDown reports whether the person left the design as it is: only the
// option that says so does, and the rejection of a change.
func (a Asked) TurnedDown() bool {
	return a.Status == "rejected" || a.Status == "answered" && a.Answer == LeaveDesign
}

// Unfollowed reports whether the person chose to change the design, and the
// change is not made.
func (a Asked) Unfollowed() bool {
	return a.Status == "answered" && a.Answer != "" && a.Answer != LeaveDesign && !a.Followed
}

// Undecided reports whether a question was answered without an option: Forma
// allows it, and answers no question twice. It says nothing until a decision
// cites the question or the option is written into it.
func (a Asked) Undecided() bool { return a.Status == "answered" && a.Answer == "" && !a.Followed }

// Waits reports whether nothing is decided yet.
func (a Asked) Waits() bool { return a.Open() || a.Undecided() }

// ByHand words how a person settles a question that no command of forma's
// answers any more, in the files of the project's folder. option is what they
// write as its answer. Each entry is a way of its own.
func (a Asked) ByHand(folder, option string) []string {
	return []string{
		fmt.Sprintf(`write "answer": %q in %s, format it with 'lgs forma fmt' and commit it`, option, path.Join(folder, "graph", a.ID, "node.json")),
		fmt.Sprintf(`make the change of the design yourself, with a decision whose "cites" holds {"ref": %q}, and commit it with its specs`, a.ID),
	}
}

// Of reports whether it is about a unit.
func (a Asked) Of(id, name string) bool {
	return slices.Contains(a.Units, id) || slices.Contains(a.ByName, name)
}

// Says reports whether it was asked in these words of a finding.
func (a Asked) Says(title, detail string) bool {
	return strings.HasSuffix(a.Name, "-"+words8(title, detail))
}

// After is what of its ID orders it by time.
func (a Asked) After() string {
	_, id, _ := strings.Cut(a.ID, "-")
	return id
}

// Found words the finding that is asked about, as the text of what is asked
// holds it, with the names and the IDs of its units. UnitsIn reads both back.
func Found(project, title string, names, ids []string) []string {
	return []string{foundIn + project + " found this:", "", foundTitle + title,
		foundUnits + strings.Join(names, ", "), foundIDs + strings.Join(ids, ", ")}
}

const (
	foundIn    = "A review of what lgs build built of "
	foundTitle = "Finding: "
	foundUnits = "Units: "
	foundIDs   = "Unit IDs: "
)

// UnitsIn reads back the units that Found worded.
func UnitsIn(text string) (names, ids []string) {
	lines := strings.Split(text, "\n")
	for i := 3; i < len(lines); i++ {
		units, ok := strings.CutPrefix(lines[i], foundUnits)
		if !ok || units == "" || !strings.HasPrefix(lines[i-1], foundTitle) || !strings.HasPrefix(lines[i-3], foundIn) {
			continue
		}
		if i+1 < len(lines) {
			if list, ok := strings.CutPrefix(lines[i+1], foundIDs); ok && list != "" {
				ids = strings.Split(list, ", ")
			}
		}
		return strings.Split(units, ", "), ids
	}
	return nil, nil
}

// An Asking is what is to be asked of the person about a finding.
type Asking struct {
	Name      string
	Text      string
	About     []string // the IDs of the units
	Options   []string // LeaveDesign is among them
	Recommend string
	Undo      string
	Edits     []DraftEdit // of a proposed change; none for a question
}

// A DraftEdit is an edit of one node as a model gives it. Its manifest is the
// JSON text of the keys to write.
type DraftEdit struct {
	Node     string `json:"node"`
	Manifest string `json:"manifest"`
	Text     string `json:"text"`
}
