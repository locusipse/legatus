package links

// What lgs build asks a person in Forma of a finding about the design: an open
// question, or a proposed change. Forma keeps both and what was decided, and
// nothing of it is kept here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// LeaveDesign is the option of every question of lgs that turns the finding
// down. A question is known as one of lgs by its name and this option.
const LeaveDesign = "Leave the design as it is: the finding is turned down."

// askedName is the name of a question or proposal of lgs: words, the digest of
// the units it is about as they were, and the digest of the finding.
var askedName = regexp.MustCompile(`^[a-z][a-z0-9-]*-([0-9a-f]{8})-[0-9a-f]{8}$`)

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
func words8(title, detail string) string { return digest([]string{title, detail})[:8] }

// UnitsDigest names units as they are now, by the key Forma gives each.
func UnitsDigest(keys map[string]string) string { return digest(keys)[:8] }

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
	About     []string `json:"about"` // the names of the units of its finding
	Nodes     []string `json:"nodes"` // the IDs of what Forma says it is about: for a change, only what it writes
	// Followed is of an answered question: a decision cites it, so the change
	// that follows from the answer is made.
	Followed bool `json:"followed"`
	// Changed are the units it is about whose specs are others now than when it
	// was decided. Only Decided fills it in.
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
// write as its answer.
func (a Asked) ByHand(folder, option string) []string {
	return []string{
		fmt.Sprintf(`write "answer": %q in %s, format it with 'lgs forma fmt' and commit it`, option, filepath.Join(folder, graph, a.ID, "node.json")),
		fmt.Sprintf(`or make the change of the design yourself, with a decision whose "cites" holds {"ref": %q}, and commit it with its specs`, a.ID),
	}
}

// Units is the digest of the units it is about, as they were when it was
// asked.
func (a Asked) Units() string { return askedName.FindStringSubmatch(a.Name)[1] }

// Says reports whether it was asked in these words of a finding.
func (a Asked) Says(title, detail string) bool {
	return strings.HasSuffix(a.Name, "-"+words8(title, detail))
}

// Asked lists what lgs asked of a project, in the order of Forma's IDs, which
// is that of time. Changed is not filled in.
func (t Tools) Asked(ctx context.Context, p Project) ([]Asked, error) {
	var all struct {
		Nodes []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"nodes"`
	}
	if err := t.ask(ctx, &all, "query", p.Folder, "status"); err != nil {
		return nil, err
	}
	out := []Asked{}
	for _, n := range all.Nodes {
		if n.Kind != Question && n.Kind != Proposed || !askedName.MatchString(n.Name) {
			continue
		}
		var r struct {
			Records []struct {
				Asked
				About []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"about"`
			} `json:"records"`
		}
		if err := t.ask(ctx, &r, "query", p.Folder, "record", n.ID); err != nil {
			return nil, err
		}
		if len(r.Records) != 1 || r.Records[0].Name != n.Name {
			return nil, fmt.Errorf("unrecognized answer of forma query record for %s", n.ID)
		}
		a := r.Records[0].Asked
		if a.Kind == Question && !slices.Contains(a.Options, LeaveDesign) {
			continue
		}
		a.About, a.Nodes = []string{}, []string{}
		for _, x := range r.Records[0].About {
			a.About, a.Nodes = append(a.About, x.Name), append(a.Nodes, x.ID)
		}
		if units := unitsIn(a.Text); len(units) > 0 {
			a.About = units
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Asked) int { return strings.Compare(a.after(), b.after()) })
	if slices.ContainsFunc(out, func(a Asked) bool { return a.Unfollowed() || a.Undecided() }) {
		cited, err := t.cited(ctx, p)
		if err != nil {
			return out, err
		}
		for i := range out {
			out[i].Followed = cited[out[i].ID]
		}
	}
	return out, nil
}

// Found words the finding that is asked about, as the text of what is asked
// holds it. unitsIn reads the units back.
func Found(project, title string, units []string) []string {
	return []string{foundIn + project + " found this:", "", foundTitle + title, foundUnits + strings.Join(units, ", ")}
}

const (
	foundIn    = "A review of what lgs build built of "
	foundTitle = "Finding: "
	foundUnits = "Units: "
)

func unitsIn(text string) []string {
	lines := strings.Split(text, "\n")
	for i := 3; i < len(lines); i++ {
		if units, ok := strings.CutPrefix(lines[i], foundUnits); ok && units != "" &&
			strings.HasPrefix(lines[i-1], foundTitle) && strings.HasPrefix(lines[i-3], foundIn) {
			return strings.Split(units, ", ")
		}
	}
	return nil
}

// Decided is Asked with Changed, which takes a copy of the project and more
// calls of forma when something was decided.
func (t Tools) Decided(ctx context.Context, p Project) ([]Asked, error) {
	out, err := t.Asked(ctx, p)
	if err != nil {
		return out, err
	}
	return out, t.changedSince(ctx, p, out)
}

// changedSince says of what was decided which of its units have other specs now.
// git has the commit that recorded the decision, and forma says what differs
// between the design there and now.
func (t Tools) changedSince(ctx context.Context, p Project, all []Asked) error {
	counts := func(a Asked) bool { return a.TurnedDown() || a.Unfollowed() || a.Undecided() }
	if !slices.ContainsFunc(all, counts) {
		return nil
	}
	return t.copied(ctx, p, func(folder string) error {
		stale := map[string][]string{} // by commit
		for i, a := range all {
			if !counts(a) {
				continue
			}
			at, err := t.decidedAt(ctx, p, folder, a)
			if err != nil {
				return err
			}
			if at == "" {
				continue // it is not committed, so nothing came after it
			}
			units, known := stale[at]
			if !known {
				if units, err = t.stale(ctx, p, folder, at); ctx.Err() != nil {
					return ctx.Err()
				} else if err != nil {
					units = nil
				}
				stale[at] = units
			}
			all[i].Changed = slices.DeleteFunc(slices.Clone(a.About), func(name string) bool {
				// A design that this forma cannot read is not known to be the same.
				return units != nil && !slices.Contains(units, name)
			})
		}
		return nil
	})
}

// decidedAt is the commit that recorded what was decided, or "" when it is not
// committed. folder is a copy of p, whose files it changes.
func (t Tools) decidedAt(ctx context.Context, p Project, folder string, a Asked) (string, error) {
	paths := literal([]string{graph + "/" + a.ID})
	left, err := git(ctx, p.Folder, append([]string{"status", "--porcelain", "--ignored", "--untracked-files=all", "--"}, paths...)...)
	if err != nil || left != "" {
		return "", err
	}
	list, err := git(ctx, p.Folder, append([]string{"log", "--format=%H", "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	at := ""
	for _, commit := range strings.Fields(list) {
		if at != "" { // the newest holds what is there now
			var r struct{ Records []Asked }
			if err := t.show(ctx, folder, commit); err != nil {
				return "", err
			}
			if t.ask(ctx, &r, "query", folder, "record", a.ID) != nil || len(r.Records) != 1 || r.Records[0].Status != a.Status || r.Records[0].Answer != a.Answer {
				break
			}
		}
		at = commit
	}
	return at, ctx.Err()
}

// show puts a copy at a commit.
func (t Tools) show(ctx context.Context, folder, commit string) error {
	_, err := git(ctx, folder, "checkout", "--quiet", "--force", "--detach", commit)
	return err
}

// stale are the units that have other specs in p than at a commit.
func (t Tools) stale(ctx context.Context, p Project, folder, commit string) ([]string, error) {
	if err := t.show(ctx, folder, commit); err != nil {
		return nil, err
	}
	var r struct {
		Units []struct {
			Name string `json:"name"`
		} `json:"units"`
	}
	out := []string{}
	err := t.ask(ctx, &r, "impact", "--json", p.Folder, folder)
	for _, u := range r.Units {
		out = append(out, u.Name)
	}
	return out, err
}

func (a Asked) after() string {
	_, id, _ := strings.Cut(a.ID, "-")
	return id
}

// cited are the records that a decision cites.
func (t Tools) cited(ctx context.Context, p Project) (map[string]bool, error) {
	out := map[string]bool{}
	return out, t.copied(ctx, p, func(folder string) error {
		d, err := t.drop(ctx, folder, "lgs reads the graph.")
		if err != nil {
			return err
		}
		for _, n := range d.Nodes {
			var m struct {
				Kind  string `json:"kind"`
				Cites []struct {
					Ref string `json:"ref"`
				} `json:"cites"`
			}
			if json.Unmarshal([]byte(n.Manifest), &m) != nil || m.Kind != "decision" {
				continue
			}
			for _, c := range m.Cites {
				out[c.Ref] = true
			}
		}
		return nil
	})
}

// NodesOf reads what a change set may write of the nodes. It fails when one is
// too large for a model turn.
func (t Tools) NodesOf(ctx context.Context, p Project, ids []string) ([]UsedBy, error) {
	return whole(t.usedBy(ctx, p, ids, math.MaxInt))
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

// Ask writes what is asked into the graph of p, unless something of its name is
// there, and commits it alone: what the person has not committed stays as it
// is. A proposed change that Forma refuses is asked as a question instead.
func (t Tools) Ask(ctx context.Context, p Project, all []Asking) error {
	return t.exclusive(ctx, func(ctx context.Context) error {
		if _, err := t.recovered(ctx, p.ID); err != nil {
			return err
		}
		there, err := t.Asked(ctx, p)
		if err != nil {
			return err
		}
		done := map[string]bool{}
		for _, x := range all {
			if done[x.Name] {
				continue // two findings in the same words of the same units
			}
			done[x.Name] = true
			if i := slices.IndexFunc(there, func(a Asked) bool { return a.Name == x.Name }); i >= 0 {
				// It may be there and not committed, when an earlier try was cut
				// short. Once it is decided, what is not committed is the person's.
				if there[i].Open() {
					if err := t.keep(ctx, p, there[i].ID, x.Name); err != nil {
						return err
					}
				}
				continue
			}
			id := ""
			if len(x.Edits) > 0 {
				if id, err = t.change(ctx, p, x); err != nil {
					id = ""
				}
			}
			if id == "" {
				if id, err = t.question(ctx, p, x); err != nil {
					return err
				}
			}
			if err := t.keep(ctx, p, id, x.Name); err != nil {
				return err
			}
		}
		return nil
	})
}

func (t Tools) question(ctx context.Context, p Project, x Asking) (string, error) {
	set, err := json.Marshal(map[string]any{"name": x.Name, "text": x.Text, "about": x.About,
		"options": x.Options, "recommend": x.Recommend, "undo": x.Undo})
	if err != nil {
		return "", err
	}
	out, err := t.forma(ctx, set, "ask", "--json", p.Folder, "-")
	var made struct {
		ID string `json:"id"`
	}
	if err == nil && (json.Unmarshal(out, &made) != nil || made.ID == "") {
		err = errors.New("unrecognized answer of forma ask")
	}
	return made.ID, err
}

// change proposes the edits. They are tried and made in a copy, and proposed as
// the difference of two copies: a drop to propose them from would be new again
// once the person turns the change down, and so be taken up again.
func (t Tools) change(ctx context.Context, p Project, x Asking) (id string, err error) {
	return id, t.copied(ctx, p, func(was string) error {
		return t.copied(ctx, p, func(next string) error {
			d, err := t.drop(ctx, next, "lgs build tries a change set.")
			if err != nil {
				return err
			}
			nodes, err := t.NodesOf(ctx, p, x.About)
			if err != nil {
				return err
			}
			edits, _, err := editsOf(nodes, x.Edits, "which is no unit of the finding")
			if err != nil {
				return err
			}
			tried, err := t.propose(ctx, next, d, "lgs-"+random(), x.Text, edits)
			if err != nil {
				return err
			}
			if _, err := t.forma(ctx, nil, "record", next, tried, "accepted"); err != nil {
				return err
			}
			for _, made := range []string{d.id, tried} {
				if err := os.RemoveAll(filepath.Join(next, graph, made)); err != nil {
					return err
				}
			}
			id, err = proposed(t.forma(ctx, []byte(x.Text), "propose", "--base", was, "--name", x.Name, "--text", "-",
				"--undo", x.Undo, "--json", p.Folder, next))
			return err
		})
	})
}

// keep commits the folder of one node that Forma wrote, and nothing else.
func (t Tools) keep(ctx context.Context, p Project, id, name string) error {
	if id != filepath.Base(id) || !strings.Contains(id, "-") {
		return fmt.Errorf("%s is no ID of a node", quoted(id))
	}
	paths := literal([]string{graph + "/" + id})
	left, err := git(ctx, p.Folder, append([]string{"status", "--porcelain", "--ignored", "--untracked-files=all", "--"}, paths...)...)
	if err != nil || left == "" {
		return err
	}
	if _, err := git(ctx, p.Folder, append([]string{"add", "--force", "--"}, paths...)...); err != nil {
		return err
	}
	_, err = git(ctx, p.Folder, append([]string{"commit", "--quiet", "--no-verify", "-m", "Ask: " + name, "--"}, paths...)...)
	return err
}
