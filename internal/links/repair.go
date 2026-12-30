package links

// For runs that an earlier lgs left open: see internal/cli/legacy.go.

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
)

// Card is one broken link with what is needed to repair it.
type Card struct {
	Label   string    `json:"label"` // of the link, for the run's result
	Project Project   `json:"project"`
	Node    Node      `json:"node"`
	Other   string    `json:"other_project"`
	OtherN  string    `json:"other_name"`
	Item    string    `json:"item"`
	Names   []string  `json:"item_names"` // as they were when last checked
	Follow  string    `json:"follow"`
	Checked Record    `json:"checked"`
	Commit  string    `json:"other_commit"` // of the other project, when read
	Exposed []Exposed `json:"exposed"`
	Digest  string    `json:"digest"`
}

func (c Card) name() string { return named(c.Names, c.Item) }

// Broken is what was found in some projects.
type Broken struct {
	Cards []Card   `json:"cards"`
	Notes []string `json:"notes"` // what cannot be repaired now, and why
	Names []string `json:"names"` // the projects looked at
	Found int      `json:"found"` // broken links, repairable or not
}

// Broken reads the broken links of the projects with the IDs or names refs.
func (t Tools) Broken(ctx context.Context, refs []string) (Broken, error) {
	out := Broken{Cards: []Card{}, Notes: []string{}, Names: []string{}}
	for _, ref := range refs {
		r, err := t.links(ctx, ref)
		var p Project
		if err == nil {
			p, err = t.project(ctx, r.Project)
		}
		if err != nil {
			if len(refs) == 1 {
				return out, err
			}
			out.Notes = append(out.Notes, fmt.Sprintf("project %s was not read: %s", quoted(ref), line(err.Error(), maxText)))
			continue
		}
		out.Names = append(out.Names, line(p.Name, maxName))
		dirty := clean(ctx, p)
		for _, l := range r.Links {
			switch l.State {
			case stateUnresolved:
				out.Notes = append(out.Notes, fmt.Sprintf("a link of %s in %s cannot be read: %s", quoted(l.NodeName), quoted(p.Name), line(l.Problem, maxText)))
			case stateBroken:
				out.Found++
				switch {
				case dirty != nil:
					out.Notes = append(out.Notes, dirty.Error())
				case l.Uncommitted:
					out.Notes = append(out.Notes, fmt.Sprintf("project %s has changes that are not committed: commit them there before the link of %s in %s is repaired", quoted(l.OtherN), quoted(l.NodeName), quoted(p.Name)))
				default:
					card, err := t.card(ctx, p, l)
					if err != nil {
						out.Notes = append(out.Notes, fmt.Sprintf("the link of %s in %s cannot be repaired now: %s", quoted(l.NodeName), quoted(p.Name), line(err.Error(), maxText)))
						continue
					}
					out.Cards = append(out.Cards, card)
				}
			}
		}
	}
	out.Notes = slices.Compact(out.Notes)
	return out, nil
}

func (t Tools) card(ctx context.Context, p Project, l Link) (Card, error) {
	c := Card{Project: p, Other: l.Other, OtherN: l.OtherN, Item: l.Item, Names: l.Names, Follow: l.Follow, Checked: l.Checked}
	if c.Names == nil {
		c.Names = []string{}
	}
	other, err := t.project(ctx, l.Other)
	if err != nil {
		return c, err
	}
	// Read before what is exposed, so that a later commit is never taken for
	// the one that was shown.
	if c.Commit, err = head(ctx, other); err != nil {
		return c, err
	}
	// A name that is not shown as it is cannot be proposed.
	if c.Exposed, err = t.exposed(ctx, other.Folder, plain); err != nil {
		return c, err
	}
	if c.Node, err = t.node(ctx, p.Folder, l.Node); err != nil {
		return c, err
	}
	c.Label = quoted(c.Node.Name) + " to " + c.name() + " in " + quoted(p.Name)
	c.Digest = digest(c)
	return c, nil
}

// Proposal names a broken link and what should replace its item: no name when
// nothing does.
type Proposal struct {
	Project string   `json:"project"`
	Node    string   `json:"node"`
	Other   string   `json:"other_project"`
	Item    string   `json:"item"`
	Digest  string   `json:"digest"`
	Names   []string `json:"items"`
	Why     string   `json:"why"`
}

// A Checked is a proposal that may be shown, or why it may not.
type Checked struct {
	OK      bool   `json:"ok"`
	Refused string `json:"refused"`
	Summary string `json:"summary"` // what the person approves
	// Stale means a project changed, so no other proposal would be taken.
	Stale bool `json:"stale"`
}

// An Applied says whether a proposal was applied.
type Applied struct {
	Applied bool   `json:"applied"`
	Why     string `json:"why"`
	Note    string `json:"note"` // of an earlier change that was put back first
}

const (
	maxNames   = 8
	maxSummary = 15000 // a question holds 16 KiB
	changed    = "a project changed since this was read, so nothing was changed; run the command again"
)

// find reads the card of the proposal's link. found is false when the link is
// not broken any more.
func (t Tools) find(ctx context.Context, x Proposal) (Card, bool, error) {
	b, err := t.Broken(ctx, []string{x.Project})
	if err != nil {
		return Card{}, false, err
	}
	for _, c := range b.Cards {
		if c.Node.ID == x.Node && c.Other == x.Other && c.Item == x.Item {
			return c, true, nil
		}
	}
	return Card{}, false, nil
}

func (c Card) exposes(name string) (Exposed, bool) {
	i := slices.IndexFunc(c.Exposed, func(e Exposed) bool { return e.Name == name })
	if i < 0 {
		return Exposed{}, false
	}
	return c.Exposed[i], true
}

// check is what code says of a proposal before a person sees it.
func (c Card) check(x Proposal) Checked {
	if len(x.Names) > maxNames {
		return Checked{Refused: fmt.Sprintf("it names %d items, and %d is the most", len(x.Names), maxNames)}
	}
	for i, name := range x.Names {
		if _, ok := c.exposes(name); !ok {
			return Checked{Refused: fmt.Sprintf("%s does not expose %q now", quoted(c.OtherN), line(name, 80))}
		}
		if slices.Contains(x.Names[:i], name) {
			return Checked{Refused: fmt.Sprintf("it names %s twice", quoted(name))}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Repair a broken link of project %s.\n\n", quoted(c.Project.Name))
	fmt.Fprintf(&b, "Old: %s requires %s of project %s, checked at %s. %s no longer exposes it.\n\n", quoted(c.Node.Name), c.name(), quoted(c.OtherN), line(c.Checked.String(), maxName), quoted(c.OtherN))
	if len(x.Names) == 0 {
		b.WriteString("Proposed: nothing replaces it, so the link is removed.\n")
	} else {
		fmt.Fprintf(&b, "Proposed, as %s is at commit %s:\n", quoted(c.OtherN), short(c.Commit))
		for _, name := range x.Names {
			e, _ := c.exposes(name)
			fmt.Fprintf(&b, "  %s (%s): %s\n", quoted(e.Name), quoted(e.Node), line(strings.Join(append(slices.Clone(e.Promises), e.Budgets...), "; "), maxText))
		}
		fmt.Fprintf(&b, "  %s\n", unshown)
	}
	fmt.Fprintf(&b, "\nWhy, in the model's words: %s\n", line(x.Why, 2000))
	fmt.Fprintf(&b, "\nWhat will change, in %s only:\n", c.Project.Folder)
	for _, name := range x.Names {
		fmt.Fprintf(&b, "  - a link from %s to %s of %s is added (%s), as one commit\n", quoted(c.Node.Name), quoted(name), quoted(c.OtherN), c.Follow)
	}
	fmt.Fprintf(&b, "  - the link to %s is removed by a change set that is accepted and committed\n", c.name())
	b.WriteString("\nApproving does this. Rejecting changes nothing; a reason asks for another proposal.")
	if b.Len() > maxSummary {
		return Checked{Refused: "it is too long to show whole"}
	}
	return Checked{OK: true, Summary: b.String()}
}

// CheckRepair says whether a proposal may be shown.
func (t Tools) CheckRepair(ctx context.Context, x Proposal) (Checked, error) {
	c, found, err := t.find(ctx, x)
	switch {
	case err != nil:
		return Checked{}, err
	case !found || c.Digest != x.Digest:
		return Checked{Refused: changed, Stale: true}, nil
	}
	return c.check(x), nil
}

// Repair applies an approved proposal: the new links, then the old one is
// removed, all or none. The same proposal asked again is answered as applied.
func (t Tools) Repair(ctx context.Context, x Proposal) (Applied, error) {
	var out Applied
	err := t.exclusive(ctx, func(ctx context.Context) (err error) {
		out, err = t.repair(ctx, x)
		return err
	})
	return out, err
}

func (t Tools) repair(ctx context.Context, x Proposal) (out Applied, _ error) {
	note, err := t.recovered(ctx, x.Project)
	if err != nil {
		return Applied{Why: line(err.Error(), 2000)}, nil
	}
	defer func() { out.Note = note }()
	c, found, err := t.find(ctx, x)
	switch {
	case err != nil:
		return t.unread(x, err)
	case !found || c.Digest != x.Digest:
		if t.made(ctx, x.Project, x) {
			return Applied{Applied: true}, nil
		}
		return Applied{Why: changed}, nil
	}
	if v := c.check(x); !v.OK {
		return Applied{Why: v.Refused}, nil
	}
	if err := t.replace(ctx, x, c); err != nil {
		return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
	}
	return Applied{Applied: true}, nil
}

// unread answers for an apply that could not read the project, so it wrote
// nothing. When the change asked for was written down as made, by an earlier
// try, that cannot be said, and the step fails.
func (t Tools) unread(asked any, err error) (Applied, error) {
	if _, made := os.Stat(t.doneFile(digest(asked))); made == nil {
		return Applied{}, err
	}
	return Applied{Why: "nothing was changed: " + line(err.Error(), 2000)}, nil
}

func (t Tools) replace(ctx context.Context, x Proposal, c Card) error {
	now, err := t.links(ctx, c.Project.ID)
	if err != nil {
		return err
	}
	d := done{Removed: []linked{{Node: c.Node.ID, Other: c.Other, Item: c.Item}}}
	return t.transact(ctx, c.Project, x, d, func(ctx context.Context, tx *transaction) error {
		for _, name := range x.Names {
			is := func(l Link) bool { return slices.Contains(l.Names, name) }
			// A link the node has already stays.
			if slices.ContainsFunc(now.Links, func(l Link) bool {
				return l.Node == c.Node.ID && l.Other == c.Other && l.State != stateBroken && is(l)
			}) {
				continue
			}
			args := []string{"link", "add", "--project", c.Project.ID}
			if c.Follow == "pinned" {
				args = append(args, "--pin")
			}
			if _, err := t.forma(ctx, nil, append(args, c.Node.ID, c.Other, name)...); err != nil {
				return err
			}
			if err := tx.step(ctx); err != nil {
				return err
			}
			after, err := t.links(ctx, c.Project.ID)
			if err != nil {
				return err
			}
			if err := recorded(after.Links, c.Node.ID, c.Other, c.Commit, c.OtherN, is); err != nil {
				return err
			}
		}
		d, err := t.drop(ctx, c.Project.Folder, fmt.Sprintf("lgs repair: %s no longer exposes %s, which %s requires.", quoted(c.OtherN), c.name(), quoted(c.Node.Name)))
		if err != nil {
			return err
		}
		edit, err := d.unlink(c.Node.ID, c.Other, c.Item)
		if err != nil {
			return err
		}
		why := "Removes the link to " + c.name() + " of " + quoted(c.OtherN) + ", which is not exposed any more."
		return t.apply(ctx, tx, d, why, "Remove the broken link of "+quoted(c.Node.Name)+" to "+c.name(), []Edit{edit})
	})
}
