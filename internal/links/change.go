package links

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

var git = tool.Git

const graph = "graph"

// clean fails when the graph of the project folder has changes no commit
// holds.
func clean(ctx context.Context, p Project) error {
	out, err := git(ctx, p.Folder, "status", "--porcelain", "--untracked-files=all", "--", graph)
	if err != nil {
		return err
	}
	if out != "" {
		return fmt.Errorf("project %s has changes that are not committed: commit or restore them in %s, then run this again", quoted(p.Name), p.Folder)
	}
	return nil
}

// files lists the files of the graph that `git ls-files` selects with how.
func files(ctx context.Context, folder string, how ...string) ([]string, error) {
	out, err := git(ctx, folder, append(append([]string{"ls-files", "-z"}, how...), "--", graph)...)
	if err != nil {
		return nil, err
	}
	return split(out), nil
}

// split takes apart what git prints with -z.
func split(out string) []string {
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
}

// ignored are the files of the graph that git ignores.
func ignored(ctx context.Context, folder string) ([]string, error) {
	return files(ctx, folder, "--others", "--ignored", "--exclude-standard")
}

// What forma writes in the folder of a node.
var formaFiles = []string{"node.json", "text.md", "change.diff", "report.json"}

// nodeOf is the folder below graph/ that holds the file, "" for none.
func nodeOf(file string) string {
	parts := strings.Split(file, "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[1]
}

// covers reports whether a file is in a node folder the change edits or that
// was not there before it. What happens to any other file meanwhile is the
// person's doing.
func (j journal) covers(file string) bool {
	node := nodeOf(file)
	return node != "" && (slices.Contains(j.Nodes, node) || !slices.Contains(j.Folders, node))
}

// writes reports whether an ignored file is one the change wrote: it was not
// there before, forma writes its name, and the change covers its node. Any
// other ignored file is the person's.
func (j journal) writes(file string) bool {
	return j.covers(file) && file == graph+"/"+nodeOf(file)+"/"+path.Base(file) &&
		slices.Contains(formaFiles, path.Base(file)) && !slices.Contains(j.Ignored, file)
}

// added are the node folders the change made, as far as they are still there.
func (j journal) added(ctx context.Context) ([]string, error) {
	all, err := files(ctx, j.Project.Folder, "--cached", "--others")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range all {
		if node := nodeOf(f); node != "" && slices.Contains(formaFiles, path.Base(f)) && !slices.Contains(j.Folders, node) {
			out = append(out, node)
		}
	}
	return out, nil
}

// left are the ignored files that putting the change back takes away: those it
// wrote, and every new one in a node folder it added, which forma would not
// read without its other files.
func (j journal) left(ctx context.Context, added []string) ([]string, error) {
	now, err := ignored(ctx, j.Project.Folder)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(now, func(f string) bool {
		return !j.writes(f) && (!slices.Contains(added, nodeOf(f)) || slices.Contains(j.Ignored, f))
	}), nil
}

// literal are the files as pathspecs that match only themselves.
func literal(files []string) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = ":(literal)" + f
	}
	return out
}

// commit commits the files of the graph that the change covers, and no other. A
// file git ignores is one of them only when the change wrote it.
func (tx *transaction) commit(ctx context.Context, message string) error {
	folder := tx.j.Project.Folder
	// With no exclude option, --others lists the ignored files too.
	now, err := files(ctx, folder, "--others", "--modified", "--deleted")
	if err != nil {
		return err
	}
	skip, err := ignored(ctx, folder)
	if err != nil {
		return err
	}
	paths := literal(slices.DeleteFunc(now, func(f string) bool { return !tx.j.covers(f) || slices.Contains(skip, f) && !tx.j.writes(f) }))
	if len(paths) == 0 {
		return errors.New("forma accepted the change set and wrote nothing")
	}
	if _, err := git(ctx, folder, append([]string{"add", "--all", "--force", "--"}, paths...)...); err != nil {
		return err
	}
	_, err = git(ctx, folder, append([]string{"commit", "--quiet", "--no-verify", "-m", message, "--"}, paths...)...)
	return err
}

// Edit is what a change set does to one node of the graph, as `forma propose
// --edits` reads it.
type Edit struct {
	Op       string         `json:"op"`
	Node     string         `json:"node"`
	Manifest map[string]any `json:"manifest,omitempty"`
	Text     *string        `json:"text,omitempty"`
}

// A drop is the text a change set is made from, with what forma shows of the
// graph beside it.
type drop struct {
	id    string
	Graph string `json:"graph"`
	Nodes []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Manifest string `json:"manifest"`
		Text     string `json:"text"`
	} `json:"nodes"`
}

// drop puts text in the inbox of the graph in folder and reads it back.
func (t Tools) drop(ctx context.Context, folder, text string) (drop, error) {
	var d drop
	name := "lgs-" + random()
	if _, err := t.forma(ctx, []byte(text+"\n"), "drop", "--name", name, folder, "-"); err != nil {
		return d, err
	}
	var inbox struct {
		Inbox []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"inbox"`
	}
	if err := t.ask(ctx, &inbox, "query", folder, "inbox"); err != nil {
		return d, err
	}
	for _, x := range inbox.Inbox {
		if x.Name == name {
			d.id = x.ID
		}
	}
	if d.id == "" {
		return d, fmt.Errorf("forma does not list the drop %s it took", name)
	}
	return d, t.ask(ctx, &d, "intake", folder, d.id)
}

// A statement names the lines of a drop, counted from 1, whose words say a part
// of a node.
type statement struct {
	Node  string `json:"node"`
	Part  string `json:"part"`
	First int    `json:"first"`
	Last  int    `json:"last"`
	Words string `json:"words"`
}

// propose makes an open proposal of the edits in the graph of folder, under
// name, and returns its ID. An error says why forma refused them. A decision
// that they add needs a statement: words of the drop that say it.
func (t Tools) propose(ctx context.Context, folder string, d drop, name, why string, edits []Edit, said ...statement) (string, error) {
	if said == nil {
		said = []statement{}
	}
	set, err := json.Marshal(map[string]any{
		"graph": d.Graph, "name": name, "text": why, "undo": "cheap",
		"edits": edits, "statements": said,
	})
	if err != nil {
		return "", err
	}
	out, err := t.forma(ctx, set, "propose", "--edits", "-", "--from", d.id, "--json", folder)
	return proposed(out, err)
}

// proposed reads the answer of forma propose.
func proposed(out []byte, err error) (string, error) {
	var made struct {
		ID      string `json:"id"`
		Applies bool   `json:"applies"`
		Why     string `json:"why"`
	}
	_ = json.Unmarshal(out, &made)
	switch {
	case err != nil && made.Why != "":
		return "", errors.New(made.Why)
	case err != nil:
		return "", err
	case made.ID == "":
		return "", errors.New("unrecognized answer of forma propose")
	case !made.Applies:
		return "", errors.New(made.Why)
	}
	return made.ID, nil
}

// apply proposes the edits, accepts them and commits the graph. forma commits
// what it accepted (an older one does not), and git what is left.
func (t Tools) apply(ctx context.Context, tx *transaction, d drop, why, message string, edits []Edit, said ...statement) error {
	// Written down first: forma's commit is known by it.
	tx.j.Proposal = "lgs-" + random()
	if err := tx.t.save(tx.j); err != nil {
		return err
	}
	id, err := t.propose(ctx, tx.j.Project.Folder, d, tx.j.Proposal, why, edits, said...)
	if err != nil {
		return err
	}
	if _, err := t.forma(ctx, nil, "record", tx.j.Project.Folder, id, "accepted"); err != nil {
		return err
	}
	if err := tx.accepted(ctx); err != nil {
		return err
	}
	if err := tx.commit(ctx, message); err != nil {
		return err
	}
	return tx.step(ctx)
}

// unlink is the edit that takes the link to item of project out of a node.
func (d drop) unlink(node, project, item string) (Edit, error) {
	for _, n := range d.Nodes {
		if n.ID != node {
			continue
		}
		var m struct {
			Requires []map[string]any `json:"requires"`
		}
		if err := json.Unmarshal([]byte(n.Manifest), &m); err != nil {
			return Edit{}, fmt.Errorf("unrecognized manifest of %s: %w", n.Name, err)
		}
		kept := slices.DeleteFunc(m.Requires, func(r map[string]any) bool { return r["project"] == project && r["item"] == item })
		// null takes the key away.
		var requires any
		if len(kept) > 0 {
			requires = kept
		}
		return Edit{Op: "change", Node: node, Manifest: map[string]any{"requires": requires}}, nil
	}
	return Edit{}, fmt.Errorf("forma does not show the node %s", node)
}
