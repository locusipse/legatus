package links

// For runs that an earlier lgs left open: see internal/cli/legacy.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The keys of a manifest a change set of a catch-up may write. A link, an
// exposed item and what a node owns are not among them.
var editable = []string{"intent", "invariants", "accept"}

// Move is one pinned link that is behind.
type Move struct {
	Node     string          `json:"node"`
	NodeName string          `json:"node_name"`
	Other    string          `json:"other_project"`
	OtherN   string          `json:"other_name"`
	Item     string          `json:"item"`
	Names    []string        `json:"item_names"`
	From     string          `json:"from"`
	To       string          `json:"to"`
	Commit   string          `json:"other_commit"` // of the other project, which the record moves to
	Versions []VersionChange `json:"versions"`
	// Touched is true when the item is not what it was when last checked.
	Touched bool      `json:"touched"`
	Now     []Exposed `json:"now"` // the item as it is exposed now
}

// VersionChange is one version walked.
type VersionChange struct {
	Version string `json:"version"`
	Changes string `json:"changes"` // yes, no or unknown
}

// UsedBy is a node whose link is touched, with the parts a change set may
// write.
type UsedBy struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Manifest string `json:"manifest"`
	Text     string `json:"text"`
}

// Behind is what a project has to catch up with.
type Behind struct {
	Label   string   `json:"label"` // the project's name, for the run's result
	Project Project  `json:"project"`
	Links   []Move   `json:"links"`
	Nodes   []UsedBy `json:"nodes"` // of the touched links
	Notes   []string `json:"notes"`
	// Stuck counts the pinned links that cannot be brought forward now:
	// behind or not readable.
	Stuck  int    `json:"stuck"`
	Digest string `json:"digest"`
}

// Touched reports whether a change reaches something the project uses.
func (b Behind) Touched() bool { return len(b.Nodes) > 0 }

// Behind reads the pinned links of the project that are behind.
func (t Tools) Behind(ctx context.Context, ref string) (Behind, error) {
	out := Behind{Links: []Move{}, Nodes: []UsedBy{}, Notes: []string{}}
	r, err := t.links(ctx, ref)
	if err != nil {
		return out, err
	}
	if out.Project, err = t.project(ctx, r.Project); err != nil {
		return out, err
	}
	out.Label = quoted(out.Project.Name)
	exposed := map[string][]Exposed{}
	commits := map[string]string{}
	var used []string
	for _, l := range r.Links {
		behind := l.State == stateChanged || l.Behind != nil && *l.Behind > 0
		if l.Follow != "latest" && (l.State == stateBroken || l.State == stateUnresolved) {
			out.Stuck++
		}
		switch {
		case l.State == stateBroken:
			out.Notes = append(out.Notes, fmt.Sprintf("a link of %s points at nothing: 'lgs repair' repairs it", quoted(l.NodeName)))
			continue
		case l.State == stateUnresolved:
			out.Notes = append(out.Notes, fmt.Sprintf("a link of %s cannot be read: %s", quoted(l.NodeName), line(l.Problem, maxText)))
			continue
		case l.Follow != "pinned" || !behind:
			continue
		case l.Uncommitted:
			out.Notes = append(out.Notes, fmt.Sprintf("project %s has changes that are not committed: commit them there before %s catches up with it", quoted(l.OtherN), quoted(l.NodeName)))
			out.Stuck++
			continue
		}
		m := Move{Node: l.Node, NodeName: l.NodeName, Other: l.Other, OtherN: l.OtherN, Item: l.Item, Names: l.Names,
			From: l.Checked.String(), To: "the latest commit", Versions: []VersionChange{},
			Touched: l.State == stateChanged, Now: []Exposed{}}
		if m.Names == nil {
			m.Names = []string{}
		}
		for _, v := range l.Versions {
			changes := "unknown"
			if v.Changes != nil {
				changes = map[bool]string{true: "yes", false: "no"}[*v.Changes]
			}
			m.Versions = append(m.Versions, VersionChange{v.Version, changes})
			m.To = "version " + v.Version
		}
		items, read := exposed[l.Other]
		if !read {
			other, err := t.project(ctx, l.Other)
			if err == nil {
				// Before what is exposed, as for a repair.
				commits[l.Other], err = head(ctx, other)
			}
			if err == nil {
				// Only the items the links name are shown, quoted.
				items, err = t.exposed(ctx, other.Folder, func(string) bool { return true })
			}
			if err != nil {
				return out, fmt.Errorf("read what %s exposes: %w", quoted(l.OtherN), err)
			}
			exposed[l.Other] = items
		}
		m.Commit = commits[l.Other]
		for _, e := range items {
			if slices.Contains(m.Names, e.Name) {
				m.Now = append(m.Now, e)
			}
		}
		if m.Touched {
			used = append(used, l.Node)
		}
		out.Links = append(out.Links, m)
	}
	if len(out.Links) == 0 {
		return out, nil
	}
	if err := clean(ctx, out.Project); err != nil {
		return out, err
	}
	if len(used) > 0 {
		if out.Nodes, err = t.NodesOf(ctx, out.Project, used); err != nil {
			return out, err
		}
	}
	out.Digest = digest(out)
	return out, nil
}

// copied runs f on a throwaway copy of the project folder, so that forma can
// try a change there.
func (t Tools) copied(ctx context.Context, p Project, f func(folder string) error) error {
	tmp, err := os.MkdirTemp("", "lgs-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	folder := filepath.Join(tmp, "projects", "project") // as in a home of Forma's
	if err := os.Mkdir(filepath.Dir(folder), 0o700); err != nil {
		return err
	}
	if _, err := run(ctx, nil, "git", "clone", "--quiet", "--no-hardlinks", p.Folder, folder); err != nil {
		return fmt.Errorf("copy %s: %w", p.Folder, err)
	}
	// A clone has none of the repository's own settings, and a change made in
	// the copy is committed as one in the project is.
	for _, key := range []string{"user.name", "user.email"} {
		if value, err := git(ctx, p.Folder, "config", "--get", key); err == nil && value != "" {
			if _, err := git(ctx, folder, "config", key, value); err != nil {
				return fmt.Errorf("copy %s: %w", p.Folder, err)
			}
		}
	}
	return f(folder)
}

// maxNode is what a model turn is given of one node, in bytes.
const maxNode = 20000

// whole takes what usedBy read when it is all.
func whole(nodes []UsedBy, left []string, err error) ([]UsedBy, error) {
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("the node %s is too large for one model turn", quoted(left[0]))
	}
	return nodes, err
}

// usedBy reads the manifests of the nodes that fit in a model turn, room bytes
// of them in all, and names those that do not. They are read in a copy, so that
// they are what is committed.
func (t Tools) usedBy(ctx context.Context, p Project, ids []string, room int) (out []UsedBy, left []string, err error) {
	out = []UsedBy{}
	err = t.copied(ctx, p, func(folder string) error {
		nodes, err := t.nodes(ctx, p, folder)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if !slices.Contains(ids, n.ID) {
				continue
			}
			var all map[string]any
			if err := json.Unmarshal(n.Manifest, &all); err != nil {
				return fmt.Errorf("unrecognized manifest of %s: %w", quoted(n.Name), err)
			}
			part := map[string]any{}
			for _, k := range editable {
				if v, ok := all[k]; ok {
					part[k] = v
				}
			}
			m, err := json.Marshal(part)
			if err != nil {
				return err
			}
			if size := len(m) + len(n.Text); size > min(maxNode, room) {
				left = append(left, n.Name)
				continue
			} else {
				room -= size
			}
			out = append(out, UsedBy{n.ID, n.Name, string(m), n.Text})
		}
		return nil
	})
	return out, left, err
}

// Draft is a change set of a catch-up, as a model gives it: the manifest of
// an edit is JSON text.
type Draft struct {
	Project string      `json:"project"`
	Digest  string      `json:"digest"`
	Edits   []DraftEdit `json:"edits"`
	Why     string      `json:"why"`
}

// A DraftEdit is an edit of one node as a model gives it. Its manifest is the
// JSON text of the keys to write.
type DraftEdit struct {
	Node     string `json:"node"`
	Manifest string `json:"manifest"`
	Text     string `json:"text"`
}

// edits turns the draft into edits of the touched nodes, and words what they
// change.
func (b Behind) edits(x Draft) ([]Edit, []string, error) {
	return editsOf(b.Nodes, x.Edits, "which is not a node whose link is touched")
}

// editsOf turns what a model drafted into edits of the nodes it may edit, and
// words what they change. other says of any other node why it may not.
func editsOf(nodes []UsedBy, drafted []DraftEdit, other string) ([]Edit, []string, error) {
	var edits []Edit
	var rows []string
	seen := map[string]bool{}
	for _, e := range drafted {
		i := slices.IndexFunc(nodes, func(n UsedBy) bool { return n.ID == e.Node })
		if i < 0 {
			return nil, nil, fmt.Errorf("it edits %q, %s", line(e.Node, 80), other)
		}
		node := nodes[i]
		if seen[e.Node] {
			return nil, nil, fmt.Errorf("it edits %s twice", quoted(node.Name))
		}
		seen[e.Node] = true
		edit := Edit{Op: "change", Node: e.Node}
		var was map[string]json.RawMessage
		if err := json.Unmarshal([]byte(node.Manifest), &was); err != nil {
			return nil, nil, err
		}
		if e.Manifest != "" {
			if err := json.Unmarshal([]byte(e.Manifest), &edit.Manifest); err != nil {
				return nil, nil, fmt.Errorf("the manifest of its edit of %s is not a JSON object", quoted(node.Name))
			}
		}
		keys := make([]string, 0, len(edit.Manifest))
		for k := range edit.Manifest {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if !slices.Contains(editable, k) {
				return nil, nil, fmt.Errorf("it writes %q, and only %s may be written", line(k, 40), strings.Join(editable, ", "))
			}
			next, err := json.Marshal(edit.Manifest[k])
			if err != nil {
				return nil, nil, err
			}
			old := "(none)"
			if v, ok := was[k]; ok {
				old = string(v)
			}
			rows = append(rows, row(node.Name, k, old, string(next)))
		}
		if e.Text != "" && strings.TrimSpace(e.Text) != strings.TrimSpace(node.Text) {
			text := e.Text
			edit.Text = &text
			rows = append(rows, row(node.Name, "text", node.Text, text))
		}
		if len(edit.Manifest) == 0 && edit.Text == nil {
			return nil, nil, fmt.Errorf("its edit of %s changes nothing", quoted(node.Name))
		}
		edits = append(edits, edit)
	}
	return edits, rows, nil
}

// maxOld is what is shown of the value an edit replaces.
const maxOld = 4000

// row words one edit. The new value is what gets written, so it is never cut:
// a summary too long to hold it is refused.
func row(node, key, old, next string) string {
	shown, label := line(old, maxOld), "old"
	if shown != line(old, len(old)) {
		label = fmt.Sprintf("old (its start only; it has %d bytes)", len(old))
	}
	return fmt.Sprintf("  %s, %s\n    %s: %s\n    new: %s", quoted(node), key, label, shown, line(next, len(next)))
}

func (b Behind) summary(x Draft, rows []string) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Bring project %s forward.\n", quoted(b.Project.Name))
	for _, m := range b.Links {
		fmt.Fprintf(&s, "\n%s requires %s of project %s: from %s to %s (commit %s).\n", quoted(m.NodeName), named(m.Names, m.Item), quoted(m.OtherN), line(m.From, maxName), line(m.To, maxName), short(m.Commit))
		var walked []string
		for _, v := range m.Versions {
			walked = append(walked, line(v.Version, maxName)+map[string]string{"yes": " changes it", "no": " does not change it", "unknown": " may change it"}[v.Changes])
		}
		if len(walked) > 0 {
			fmt.Fprintf(&s, "  versions: %s\n", strings.Join(walked, "; "))
		}
		if m.Touched {
			s.WriteString("  what it uses is not what was checked\n")
			for _, e := range m.Now {
				fmt.Fprintf(&s, "  now: %s: %s\n", quoted(e.Name), line(strings.Join(append(slices.Clone(e.Promises), e.Budgets...), "; "), maxText))
			}
			fmt.Fprintf(&s, "  %s\n", unshown)
		} else {
			s.WriteString("  what it uses is unchanged\n")
		}
	}
	switch {
	case !b.Touched():
		s.WriteString("\nNo change reaches anything the project uses, so no fix is drafted.\n")
	case len(rows) == 0:
		fmt.Fprintf(&s, "\nNo fix is proposed. Why, in the model's words: %s\n", line(x.Why, 2000))
	default:
		fmt.Fprintf(&s, "\nFixes, drafted by a model and checked by forma:\n%s\nWhy, in the model's words: %s\n", strings.Join(rows, "\n"), line(x.Why, 2000))
	}
	fmt.Fprintf(&s, "\nWhat will change, in %s only:\n", b.Project.Folder)
	for _, m := range b.Links {
		fmt.Fprintf(&s, "  - the record of the link of %s to %s moves to commit %s of %s (%s), as one commit\n", quoted(m.NodeName), named(m.Names, m.Item), short(m.Commit), quoted(m.OtherN), line(m.To, maxName))
	}
	if len(rows) > 0 {
		s.WriteString("  - the fixes above are a change set that is accepted and committed\n")
	}
	s.WriteString("\nApproving does all of it. Rejecting changes nothing")
	if b.Touched() {
		s.WriteString("; a reason asks for another draft")
	}
	s.WriteString(".")
	return s.String()
}

// checkDraft is what code and forma say of a draft before a person sees it.
func (t Tools) checkDraft(ctx context.Context, x Draft) (Behind, []Edit, Checked, error) {
	b, err := t.Behind(ctx, x.Project)
	if err != nil {
		return b, nil, Checked{}, err
	}
	if len(b.Links) == 0 || b.Digest != x.Digest {
		return b, nil, Checked{Refused: changed, Stale: true}, nil
	}
	edits, rows, err := b.edits(x)
	if err != nil {
		return b, nil, Checked{Refused: err.Error()}, nil
	}
	if len(edits) > 0 {
		err = t.copied(ctx, b.Project, func(folder string) error {
			d, err := t.drop(ctx, folder, "lgs catch-up tries a change set.")
			if err == nil {
				_, err = t.propose(ctx, folder, d, "lgs-"+random(), why(x), edits)
			}
			return err
		})
		if err != nil {
			return b, nil, Checked{Refused: "forma refuses it: " + line(err.Error(), 2000)}, nil
		}
	}
	summary := b.summary(x, rows)
	if len(summary) > maxSummary {
		return b, nil, Checked{Refused: "it is too long to show whole: change less"}, nil
	}
	return b, edits, Checked{OK: true, Summary: summary}, nil
}

func why(x Draft) string {
	if w := line(x.Why, 2000); w != "" {
		return w
	}
	return "Catches up with the projects this one requires."
}

// CheckCatchUp says whether a draft may be shown. It changes nothing.
func (t Tools) CheckCatchUp(ctx context.Context, x Draft) (Checked, error) {
	_, _, v, err := t.checkDraft(ctx, x)
	return v, err
}

// CatchUp applies an approved draft: the records move and the change set is
// accepted, all or none. The same draft asked again is answered as applied.
func (t Tools) CatchUp(ctx context.Context, x Draft) (Applied, error) {
	var out Applied
	err := t.exclusive(ctx, func(ctx context.Context) (err error) {
		out, err = t.catchUp(ctx, x)
		return err
	})
	return out, err
}

func (t Tools) catchUp(ctx context.Context, x Draft) (out Applied, _ error) {
	note, err := t.recovered(ctx, x.Project)
	if err != nil {
		return Applied{Why: line(err.Error(), 2000)}, nil
	}
	defer func() { out.Note = note }()
	b, edits, v, err := t.checkDraft(ctx, x)
	switch {
	case err != nil:
		return t.unread(x, err)
	case !v.OK:
		if v.Stale && t.made(ctx, x.Project, x) {
			return Applied{Applied: true}, nil
		}
		return Applied{Why: v.Refused}, nil
	}
	if err := t.forward(ctx, b, x, edits); err != nil {
		return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
	}
	return Applied{Applied: true}, nil
}

const catchUpMessage = "Catch up with the projects this one requires"

func (t Tools) forward(ctx context.Context, b Behind, x Draft, edits []Edit) error {
	var d done
	for _, m := range b.Links {
		d.Moved = append(d.Moved, linked{m.Node, m.Other, m.Item, m.Commit})
	}
	return t.transact(ctx, b.Project, x, d, func(ctx context.Context, tx *transaction) error {
		for _, m := range b.Links {
			if _, err := t.forma(ctx, nil, "link", "move", "--project", b.Project.ID, m.Node, m.Item); err != nil {
				return err
			}
			if err := tx.step(ctx); err != nil {
				return err
			}
		}
		after, err := t.links(ctx, b.Project.ID)
		if err != nil {
			return err
		}
		for _, m := range b.Links {
			if err := recorded(after.Links, m.Node, m.Other, m.Commit, m.OtherN, func(l Link) bool { return l.Item == m.Item }); err != nil {
				return err
			}
		}
		if len(edits) == 0 {
			return nil
		}
		d, err := t.drop(ctx, b.Project.Folder, "lgs catch-up: fixes for what changed in the projects this one requires.")
		if err != nil {
			return err
		}
		return t.apply(ctx, tx, d, why(x), catchUpMessage, edits)
	})
}
