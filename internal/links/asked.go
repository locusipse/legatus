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
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/inquiry"
	"github.com/locusipse/legatus/internal/tool"
)

// What is asked, as internal/inquiry has it.
type (
	Asked     = inquiry.Asked
	Asking    = inquiry.Asking
	DraftEdit = inquiry.DraftEdit
)

const (
	LeaveDesign = inquiry.LeaveDesign
	Question    = inquiry.Question
	Proposed    = inquiry.Proposed
)

var (
	AskedName   = inquiry.AskedName
	UnitsDigest = inquiry.UnitsDigest
	Found       = inquiry.Found
	askedName   = inquiry.NameForm
	unitsIn     = inquiry.UnitsIn
)

// Asked lists what lgs asked of a project, in the order of Forma's IDs, which
// is that of time. Changed is not filled in.
func (t Tools) Asked(ctx context.Context, p Project) ([]Asked, error) {
	return t.asked(ctx, p, false)
}

// Answered lists every answered question of a project, in that order: what lgs
// asked, and what else did, such as forma intake.
func (t Tools) Answered(ctx context.Context, p Project) ([]Asked, error) {
	return t.asked(ctx, p, true)
}

func (t Tools) asked(ctx context.Context, p Project, every bool) ([]Asked, error) {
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
		if n.Kind != Question && (every || n.Kind != Proposed) || !every && !askedName.MatchString(n.Name) {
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
		if every && a.Status != "answered" || !every && a.Kind == Question && !slices.Contains(a.Options, LeaveDesign) {
			continue
		}
		a.About, a.Nodes = []string{}, []string{}
		for _, x := range r.Records[0].About {
			a.About, a.Nodes = append(a.About, x.Name), append(a.Nodes, x.ID)
		}
		names, ids := unitsIn(a.Text)
		a.Units = slices.Compact(slices.Sorted(slices.Values(slices.Concat(a.Nodes, ids))))
		if a.Kind == Proposed && len(names) > 0 {
			a.About = names
			if len(ids) == 0 {
				a.ByName = names
			}
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Asked) int { return strings.Compare(a.After(), b.After()) })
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

// Decided is Asked with Changed, which takes a copy of the project and more
// calls of forma when something was asked.
func (t Tools) Decided(ctx context.Context, p Project) ([]Asked, error) {
	out, err := t.Asked(ctx, p)
	if err != nil {
		return out, err
	}
	return out, t.changedSince(ctx, p, out)
}

// changedSince says of what was asked which of its units have other specs now.
// git has the commit that recorded how it stands, and forma gives the keys of
// the units there and now.
func (t Tools) changedSince(ctx context.Context, p Project, all []Asked) error {
	if len(all) == 0 {
		return nil
	}
	return t.copied(ctx, p, func(folder string) error {
		now, err := t.keys(ctx, p, folder)
		if err != nil {
			return err
		}
		then := map[string]unitKeys{} // by commit
		for i, a := range all {
			at, err := t.decidedAt(ctx, p, folder, a)
			if err != nil {
				return err
			}
			if at == "" {
				continue // it is not committed, so nothing came after it
			}
			was, known := then[at]
			if !known {
				if err := t.show(ctx, folder, at); err != nil {
					return err
				}
				if was, err = t.keys(ctx, p, folder); ctx.Err() != nil {
					return ctx.Err()
				} else if err != nil {
					was = unitKeys{} // this forma cannot read that design: it is not known to be the same
				}
				then[at] = was
			}
			for id, u := range was {
				if slices.Contains(a.ByName, u.name) {
					all[i].ByName = slices.DeleteFunc(slices.Clone(all[i].ByName), func(name string) bool { return name == u.name })
					if !slices.Contains(a.Units, id) {
						all[i].Units = append(all[i].Units, id)
					}
				}
			}
			for _, id := range all[i].Units {
				if now[id].key == "" || now[id].key != was[id].key {
					all[i].Changed = append(all[i].Changed, id)
				}
			}
		}
		return nil
	})
}

// unitKeys are the units of a design by their IDs. The key is Forma's, which
// changes when the spec of the unit or of one it requires says something else.
type unitKeys map[string]struct{ name, key string }

// keys reads the units of a copy. forma units reads only projects of a home of
// Forma's, so it is given one that holds the copy alone, with no repository.
func (t Tools) keys(ctx context.Context, p Project, folder string) (unitKeys, error) {
	data, err := tool.RunEnv(ctx, homeOf(folder), nil, t.Forma, "units", p.ID)
	if err != nil {
		return nil, fmt.Errorf("forma units: %w", err)
	}
	var r struct {
		Units []struct {
			Unit string `json:"unit"`
			ID   string `json:"id"`
			Key  string `json:"key"`
		} `json:"units"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("unrecognized answer of forma units: %w", err)
	}
	out := unitKeys{}
	for _, u := range r.Units {
		out[u.ID] = struct{ name, key string }{u.Unit, u.Key}
	}
	return out, nil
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

// cited are the records that a decision cites.
func (t Tools) cited(ctx context.Context, p Project) (map[string]bool, error) {
	out := map[string]bool{}
	return out, t.copied(ctx, p, func(folder string) error {
		nodes, err := t.nodes(ctx, p, folder)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			var m struct {
				Kind  string `json:"kind"`
				Cites []struct {
					Ref string `json:"ref"`
				} `json:"cites"`
			}
			if json.Unmarshal(n.Manifest, &m) != nil || m.Kind != "decision" {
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

// Ask writes what is asked into the graph of p, unless something of its name is
// there, and forma commits it alone: what the person has not committed stays as
// it is. A proposed change that forma refuses is asked as a question instead.
//
// left names those that an earlier try wrote and did not commit and that are
// asked in other words now: they stay as they are, and the person is told.
func (t Tools) Ask(ctx context.Context, p Project, all []Asking) (left []string, _ error) {
	err := t.exclusive(ctx, func(ctx context.Context) error {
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
				if there[i].Open() {
					kept, err := t.askedAgain(ctx, p, there[i], x)
					if err != nil {
						return err
					}
					if kept {
						left = append(left, x.Name)
					}
				}
				continue
			}
			if len(x.Edits) > 0 && t.keepProposal(ctx, p, x) == nil {
				continue
			}
			if err := t.question(ctx, p, x); err != nil {
				return err
			}
		}
		return nil
	})
	return left, err
}

// askedAgain has forma commit what an earlier try wrote and did not commit: the
// same is asked again. What was asked in other words stays as it is, and it is
// reported when it is not committed.
func (t Tools) askedAgain(ctx context.Context, p Project, there Asked, x Asking) (uncommitted bool, _ error) {
	var err error
	kind := there.Kind
	switch {
	case kind == Question:
		err = t.question(ctx, p, x)
	case len(x.Edits) > 0:
		err = t.keepProposal(ctx, p, x)
	}
	var no *refusal
	if err != nil && !errors.As(err, &no) {
		return false, err
	}
	// As forma does, only a node that no commit holds is taken as not committed:
	// what a person wrote into one since is theirs.
	held, err := git(ctx, p.Folder, "ls-tree", "HEAD", "--", graph+"/"+there.ID+"/node.json")
	return held == "", err
}

func (t Tools) question(ctx context.Context, p Project, x Asking) error {
	set, err := json.Marshal(map[string]any{"name": x.Name, "text": x.Text, "about": x.About,
		"options": x.Options, "recommend": x.Recommend, "undo": x.Undo})
	if err != nil {
		return err
	}
	out, err := run(ctx, set, t.Forma, "ask", "--commit", "--json", p.Folder, "-")
	if no := refusedBy(out); no != nil {
		return no
	}
	if err != nil {
		return fmt.Errorf("forma ask: %w", err)
	}
	var made struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(out, &made) != nil || made.ID == "" {
		return errors.New("unrecognized answer of forma ask")
	}
	return nil
}

// keepProposal keeps the edits, of the units of the finding only, as a proposal.
func (t Tools) keepProposal(ctx context.Context, p Project, x Asking) error {
	nodes, err := t.NodesOf(ctx, p, x.About)
	if err != nil {
		return err
	}
	edits, _, err := editsOf(nodes, x.Edits, "which is no unit of the finding")
	if err != nil {
		return err
	}
	a, err := t.design(ctx, "propose", p, designChange{Name: x.Name, Text: x.Text, Undo: x.Undo, Edits: edits, Message: "Ask: " + x.Name})
	if err == nil && a.Proposal == "" {
		err = errors.New("unrecognized answer of forma change propose")
	}
	return err
}
