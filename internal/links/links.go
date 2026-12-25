// Package links does the work that joins two projects: repairing a link that
// points at nothing, and bringing a pinned project forward. It reads and
// changes projects with forma's commands, and asks planar which projects
// there are. It opens no file of theirs.
//
// git is used for what no command of forma does: to see that a graph has no
// uncommitted change, to commit an accepted change set, to put a graph back
// when a change fails or is cut short, and to copy a project folder to try a
// change set in.
package links

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// commandWait is how long one command may take.
const commandWait = time.Minute

// Tools are the programs the work asks.
type Tools struct {
	Forma  string
	Planar string // "" when there is none
	Home   string // the Legatus home
}

// run runs a command and returns what it wrote on stdout. Its error holds
// what it wrote on stderr.
func run(ctx context.Context, stdin []byte, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if a, ok := ctx.Value(applyingKey{}).(*applying); ok {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.ExtraFiles = []*os.File{a.lock}
	}
	var errw bytes.Buffer
	cmd.Stderr = &errw
	out, err := cmd.Output()
	if err != nil {
		said := strings.TrimSpace(errw.String())
		if said == "" {
			said = err.Error()
		}
		return out, errors.New(said)
	}
	return out, nil
}

func (t Tools) forma(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := run(ctx, stdin, t.Forma, args...)
	if err != nil {
		return out, fmt.Errorf("forma %s: %w", args[0], err)
	}
	return out, nil
}

// ask runs a forma command that answers in JSON.
func (t Tools) ask(ctx context.Context, into any, args ...string) error {
	out, err := t.forma(ctx, nil, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, into); err != nil {
		return fmt.Errorf("unrecognized answer of forma %s: %w", args[0], err)
	}
	return nil
}

// Project is a project of this machine.
type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// Projects lists the projects forma has. One that cannot be read is left out.
func (t Tools) Projects(ctx context.Context) ([]Project, error) {
	out, err := run(ctx, nil, t.Forma, "project", "list", "--json")
	var list []Project
	if json.Unmarshal(out, &list) != nil {
		if err == nil {
			err = errors.New("unrecognized answer")
		}
		return nil, fmt.Errorf("forma project list: %w", err)
	}
	return list, nil
}

// Link is one link of a project, as `forma link list --json` gives it.
type Link struct {
	Node     string   `json:"node"`
	NodeName string   `json:"node_name"`
	Other    string   `json:"other_project"`
	OtherN   string   `json:"other_project_name"`
	Item     string   `json:"item"`
	Names    []string `json:"item_names"`
	Follow   string   `json:"follow"`
	Checked  Record   `json:"checked"`
	State    string   `json:"state"`
	Behind   *int     `json:"versions_behind"`
	Versions []struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
		Changes *bool  `json:"changes_item"`
	} `json:"versions"`
	Uncommitted bool   `json:"uncommitted"`
	Problem     string `json:"problem"`
}

// Record is what a link was last checked against.
type Record struct {
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit"`
}

func (r Record) String() string {
	if r.Version != "" {
		return "version " + r.Version
	}
	return "commit " + short(r.Commit)
}

const (
	stateBroken     = "broken"
	stateChanged    = "changed"
	stateUnresolved = "unresolved"
)

type report struct {
	Project string `json:"project"`
	Links   []Link `json:"links"`
}

// links reads the links of the project ref, or of the current directory when
// ref is "".
func (t Tools) links(ctx context.Context, ref string) (report, error) {
	args := []string{"link", "list", "--json"}
	if ref != "" {
		args = append(args, "--project", ref)
	}
	var r report
	err := t.ask(ctx, &r, args...)
	return r, err
}

// Find resolves ref, a project's ID or name, or "" for the current
// directory's, to the project.
func (t Tools) Find(ctx context.Context, ref string) (Project, error) {
	r, err := t.links(ctx, ref)
	if err != nil {
		return Project{}, err
	}
	return t.project(ctx, r.Project)
}

func (t Tools) project(ctx context.Context, id string) (Project, error) {
	list, err := t.Projects(ctx)
	if err != nil {
		return Project{}, err
	}
	for _, p := range list {
		if p.ID == id {
			return p, nil
		}
	}
	return Project{}, fmt.Errorf("forma does not list the project %s", id)
}

// All lists the projects of forma and of planar's registry that have a
// folder. What planar cannot say is left out.
func (t Tools) All(ctx context.Context) ([]Project, error) {
	list, err := t.Projects(ctx)
	if err != nil || t.Planar == "" {
		return list, err
	}
	var registry struct {
		Projects []struct {
			Project
			Requires []json.RawMessage `json:"requires"`
		} `json:"projects"`
	}
	out, err := run(ctx, nil, t.Planar, "project", "list", "--json")
	if err != nil || json.Unmarshal(out, &registry) != nil {
		return list, nil
	}
	for _, p := range registry.Projects {
		if len(p.Requires) > 0 && !slices.ContainsFunc(list, func(have Project) bool { return have.ID == p.ID }) {
			list = append(list, p.Project)
		}
	}
	return list, nil
}

// Exposed is one name a project exposes now, with what it says of it.
type Exposed struct {
	Name     string   `json:"name"`
	Node     string   `json:"node"`
	Promises []string `json:"promises"`
	Budgets  []string `json:"budgets"`
}

type evals struct {
	Evals []struct {
		Kind    string `json:"kind"`
		Text    string `json:"text"`
		Subject string `json:"subject"`
		Under   string `json:"under"` // the limit of a budget
	} `json:"evals"`
}

const (
	maxExposed = 200
	maxText    = 600
)

// exposed reads the names a project's graph exposes with a promise or a
// budget: forma has no command that lists the exposed items, and `query
// evals` names these. A name that two nodes expose is left out, as no command
// can link to it by name. usable says which names are wanted.
func (t Tools) exposed(ctx context.Context, folder string, usable func(name string) bool) ([]Exposed, error) {
	var status struct {
		Nodes []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Total int    `json:"total"`
		} `json:"nodes"`
	}
	if err := t.ask(ctx, &status, "query", folder, "status"); err != nil {
		return nil, err
	}
	found := map[string]*Exposed{}
	twice := map[string]bool{}
	var order []string
	for _, n := range status.Nodes {
		if n.Total == 0 {
			continue
		}
		var e evals
		if err := t.ask(ctx, &e, "query", folder, "evals", n.ID); err != nil {
			return nil, err
		}
		for _, v := range e.Evals {
			if v.Kind != "promise" && v.Kind != "budget" {
				continue
			}
			for _, name := range strings.Split(v.Subject, ", ") {
				// A name is an argument of forma link add: one that would be
				// read as a flag is left out.
				if name == "" || strings.HasPrefix(name, "-") || !usable(name) {
					continue
				}
				x := found[name]
				if x == nil {
					x = &Exposed{Name: name, Node: n.Name, Promises: []string{}, Budgets: []string{}}
					found[name] = x
					order = append(order, name)
				} else if x.Node != n.Name {
					twice[name] = true
					continue
				}
				if v.Kind == "promise" {
					x.Promises = append(x.Promises, line(v.Text, maxText))
				} else {
					x.Budgets = append(x.Budgets, line(budget(v.Text, v.Under), maxText))
				}
			}
		}
	}
	out := []Exposed{}
	for _, name := range order {
		if !twice[name] && len(out) < maxExposed {
			out = append(out, *found[name])
		}
	}
	return out, nil
}

// Node is what a requiring node says of itself.
type Node struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Intent string   `json:"intent"`
	Says   []string `json:"says"`
}

func (t Tools) node(ctx context.Context, folder, id string) (Node, error) {
	n := Node{Says: []string{}}
	var q struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Intent string `json:"intent"`
	}
	if err := t.ask(ctx, &q, "query", folder, "node", id); err != nil {
		return n, err
	}
	var e evals
	if err := t.ask(ctx, &e, "query", folder, "evals", id); err != nil {
		return n, err
	}
	n.ID, n.Name, n.Intent = q.ID, q.Name, line(q.Intent, maxText)
	for _, v := range e.Evals {
		if len(n.Says) < 30 {
			n.Says = append(n.Says, line(v.Kind+": "+budget(v.Text, v.Under)+" "+v.Subject, maxText))
		}
	}
	return n, nil
}

// budget words what is measured with its limit, when it has one.
func budget(measure, under string) string {
	if under == "" {
		return measure
	}
	return measure + " under " + under
}

// unshown is said wherever a person approves what another project exposes.
const unshown = "forma does not show what an item takes, gives or fails, or what it said before: look at that commit for them."

// head is the last commit of a project's folder, which is what forma link add
// and link move record.
func head(ctx context.Context, p Project) (string, error) {
	return git(ctx, p.Folder, "rev-parse", "--verify", "HEAD^{commit}")
}

func short(commit string) string { return commit[:min(12, len(commit))] }

// recorded fails unless the link of node to item of other holds commit: the
// other project may have changed between the question and the writing.
func recorded(links []Link, node, other, commit, otherName string, is func(Link) bool) error {
	for _, l := range links {
		if l.Node == node && l.Other == other && l.State != stateBroken && is(l) {
			if l.Checked.Commit == commit {
				return nil
			}
			break
		}
	}
	return fmt.Errorf("project %s is not at commit %s, which was shown, any more", quoted(otherName), short(commit))
}

const maxName = 200

// plain reports whether a name a project gave is one line as it is, so that
// it is shown as what it is.
func plain(name string) bool { return line(name, maxName) == name }

// quoted is a name a project gave, in quotes on one line.
func quoted(name string) string { return strconv.Quote(line(name, maxName)) }

// named words the names of the item with the ID. When one cannot be shown as
// it is, the ID says which item is meant.
func named(names []string, id string) string {
	if len(names) == 0 {
		return quoted(id)
	}
	all := make([]string, len(names))
	unshowable := false
	for i, name := range names {
		all[i] = quoted(name)
		unshowable = unshowable || !plain(name)
	}
	s := strings.Join(all, ", ")
	if unshowable {
		s += " (ID " + quoted(id) + ")"
	}
	return s
}

// line makes text of a project one line of at most max bytes, so that it
// cannot pose as other lines of what a person is shown.
func line(text string, max int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(text) <= max {
		return text
	}
	for max > 0 && !utf8.RuneStart(text[max]) {
		max--
	}
	return text[:max] + " [cut]"
}

func digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain values are given
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func random() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
