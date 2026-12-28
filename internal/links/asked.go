package links

// What lgs build asks a person in Forma of a finding about the design: an open
// question, or a proposed change. Forma keeps both and what was decided, and
// nothing of it is kept here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return words + "-" + UnitsDigest(keys) + "-" + digest([]string{title, detail})[:8]
}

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
	About     []string `json:"about"` // the names of the nodes
	Nodes     []string `json:"nodes"` // and their IDs
	// Followed is of an answered question: a decision cites it, so the change
	// that follows from the answer is made.
	Followed bool `json:"followed"`
}

// The kinds.
const (
	Question = "question"
	Proposed = "proposal"
)

// Open reports whether the person has not decided.
func (a Asked) Open() bool { return a.Status == "open" }

// TurnedDown reports whether the person left the design as it is. An answer
// that names no option leaves it so too.
func (a Asked) TurnedDown() bool {
	return a.Status == "rejected" || a.Status == "answered" && (a.Answer == LeaveDesign || a.Answer == "")
}

// Unfollowed reports whether the person chose to change the design, and the
// change is not made.
func (a Asked) Unfollowed() bool { return a.Status == "answered" && !a.TurnedDown() && !a.Followed }

// Units is the digest of the units it is about, as they were when it was
// asked.
func (a Asked) Units() string { return askedName.FindStringSubmatch(a.Name)[1] }

// Asked lists what lgs asked of a project, in the order of Forma's IDs, which
// is that of time.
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
	unfollowed := false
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
		unfollowed = unfollowed || a.Unfollowed()
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Asked) int { return strings.Compare(a.after(), b.after()) })
	if !unfollowed {
		return out, nil
	}
	cited, err := t.cited(ctx, p)
	for i := range out {
		out[i].Followed = cited[out[i].ID]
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

// NodesOf reads what a change set may write of the nodes, none of one that is
// too large for a model turn.
func (t Tools) NodesOf(ctx context.Context, p Project, ids []string) ([]UsedBy, error) {
	return t.usedBy(ctx, p, ids)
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
		for _, x := range all {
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
			nodes, err := t.usedBy(ctx, p, x.About)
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
