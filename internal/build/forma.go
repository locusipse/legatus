package build

// What is asked of forma, through its command line: `forma units` for the
// design and what is built of it, `forma green` for what may be built and
// `forma results` for what was found. Nothing else of forma's is read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// Tools are the programs the work asks.
type Tools struct {
	Forma     string
	Centurion string // needed for the rehearsal alone
	Self      string // the running lgs, which is the stand-ins of the rehearsal
	Home      string // the Legatus home
}

// Find resolves a project's ID or name, or "" for the current directory's.
func (t Tools) Find(ctx context.Context, ref string) (links.Project, error) {
	return links.Tools{Forma: t.Forma, Home: t.Home}.Find(ctx, ref)
}

// ask runs a forma command that answers in JSON, and takes an answer it gave
// with an exit code that is not zero.
func (t Tools) ask(ctx context.Context, into any, args ...string) error {
	out, err := tool.Run(ctx, nil, t.Forma, args...)
	if json.Unmarshal(out, into) != nil {
		if err == nil {
			err = errors.New("unrecognized answer")
		}
		return fmt.Errorf("forma %s: %s", args[0], tool.Line(err.Error(), maxText))
	}
	return nil
}

// maxText is how much of a text of another tool's is shown on a line.
const maxText = 600

// Repository is a repository of a project, as `forma units` gives it.
type Repository struct {
	Name string `json:"name"`
	Path string `json:"path"` // "" when it is not on this machine
	Head string `json:"head"`
	Base string `json:"base"` // the commit a build starts from
	From string `json:"from"` // the build branch that commit is of
	Left string `json:"left"` // a build branch that is not merged and not gone on from
	Last int    `json:"last"` // the highest number of a build branch
	// Why it cannot be built from, as a shallow clone cannot; "" when it can.
	Problem string `json:"problem"`
}

// Loaded is the results forma holds now.
type Loaded struct {
	Forma   string   `json:"forma"`
	Version int      `json:"version"`
	Graph   string   `json:"graph"`
	Runner  string   `json:"runner"`
	Results []Result `json:"results"`
}

// Answer is what `forma units` answers: the units, or a refusal.
type Answer struct {
	Forma   string `json:"forma"`
	Version int    `json:"version"`
	Refused string `json:"refused"`
	Why     string `json:"why"`
	Project struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Folder string `json:"folder"`
	} `json:"project"`
	Graph        string       `json:"graph"`
	Committed    bool         `json:"committed"`
	Repositories []Repository `json:"repositories"`
	Units        []*Unit      `json:"units"` // in the order of the plan
	Selected     []string     `json:"selected"`
	Unowned      []string     `json:"unowned"`
	Results      *Loaded      `json:"results"`
}

// parseAnswer reads an answer of `forma units`. Names that become paths here
// are checked.
func parseAnswer(data []byte) (Answer, error) {
	var a Answer
	bad := errors.New("forma units: unrecognized answer; run 'lgs update'")
	if json.Unmarshal(data, &a) != nil || a.Forma != "units" || a.Version != 1 {
		return a, bad
	}
	if a.Refused != "" {
		return a, nil
	}
	if a.Graph == "" || !plainName(a.Project.ID) || slices.ContainsFunc(a.Units, func(u *Unit) bool { return u == nil || !plainName(u.Unit) }) {
		return a, bad
	}
	return a, nil
}

// Units asks forma for a project's units, and for the specs of those named.
func (t Tools) Units(ctx context.Context, project, node string, at map[string]string, specs ...string) (Answer, error) {
	args := []string{"units"}
	if node != "" {
		args = append(args, "--node", node)
	}
	for _, name := range slices.Sorted(maps.Keys(at)) {
		args = append(args, "--at", name+"="+at[name])
	}
	for _, unit := range specs {
		args = append(args, "--spec", unit)
	}
	out, err := tool.Run(ctx, nil, t.Forma, append(args, project)...)
	a, bad := parseAnswer(out)
	if bad != nil && err != nil {
		bad = fmt.Errorf("forma units: %s", tool.Line(err.Error(), maxText))
	}
	return a, bad
}

// results gives forma the results, as `forma results` takes them.
func (t Tools) results(ctx context.Context, folder string, r Loaded) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "lgs-results-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	_, err = tool.Run(ctx, nil, t.Forma, "results", folder, f.Name())
	return err
}

// Node is a node of a graph.
type Node struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Green is what `forma green` says of a node, or of the whole project.
type Green struct {
	Green   bool   `json:"green"`
	Graph   string `json:"graph"`
	Node    *Node  `json:"node"`
	Missing struct {
		Errors []string `json:"errors"`
		Gaps   []struct {
			File    string `json:"file"`
			Line    int    `json:"line"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"gaps"`
		Records []Node `json:"records"`
		Specs   []struct {
			Path  string `json:"path"`
			State string `json:"state"`
		} `json:"specs"`
	} `json:"missing"`
	// Of a node with specs to write: the files among the specs that no commit
	// of the project holds as they are, or Unread when that cannot be seen.
	Folder string   `json:"-"`
	Edited []string `json:"-"`
	Unread bool     `json:"-"`
	// Said is what forma itself says of a node that is not green.
	Said []string `json:"-"`
}

// Green asks forma whether the node and all under it is ready to be built; ""
// asks for the whole project.
func (t Tools) Green(ctx context.Context, folder, node string) (Green, error) {
	var g Green
	args := []string{"green", "--json", folder}
	if node != "" {
		args = append(args, node)
	}
	err := t.ask(ctx, &g, args...)
	g.Folder = folder
	if err == nil && g.Green && g.Graph == "" {
		err = errors.New("forma green: unrecognized answer; run 'lgs update'")
	}
	if err == nil && !g.Green {
		// It exits with 1 for a node that is not green.
		out, _ := tool.Run(ctx, nil, t.Forma, slices.DeleteFunc(args, func(a string) bool { return a == "--json" })...)
		g.Said = strings.Split(strings.TrimSpace(string(out)), "\n")
	}
	if err == nil && !g.Green && len(g.Missing.Specs) > 0 {
		g.Edited, g.Unread = nil, false
		var dirs []string
		for _, s := range g.Missing.Specs {
			dirs = append(dirs, path.Dir(s.Path))
		}
		slices.Sort(dirs)
		if g.Edited, err = uncommitted(ctx, folder, slices.Compact(dirs)); err != nil {
			g.Unread, err = true, nil
		}
	}
	return g, err
}

// uncommitted are the .md files directly in the folders of a project, which
// 'forma spec' writes and removes, that no commit holds as they are, also those
// that git ignores.
func uncommitted(ctx context.Context, folder string, dirs []string) ([]string, error) {
	args := []string{"status", "--porcelain", "-z", "--no-renames", "--ignored", "--untracked-files=all", "--"}
	for _, dir := range dirs {
		args = append(args, ":(literal)"+dir)
	}
	out, err := tool.GitRead(ctx, folder, nil, args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range strings.Split(string(out), "\x00") {
		if len(entry) <= 3 {
			continue
		}
		if file := entry[3:]; path.Ext(file) == ".md" && slices.Contains(dirs, path.Dir(file)) {
			files = append(files, file)
		}
	}
	return files, nil
}

// maxGreen is how many lines of what forma says are shown.
const maxGreen = 40

// NotGreen says why nothing is built of a node that is not green: what forma
// says of it, and how its commands are run through lgs.
func (g Green) NotGreen(node, project string) string {
	what := "the project " + tool.Quoted(project)
	if node != "" {
		what = tool.Quoted(node) + " of " + what
	}
	folder := Word(g.Folder)
	out := []string{what + " is not green, so nothing is built. Forma says:"}
	// A command that would write over what no commit holds is not shown.
	unsafe := len(g.Edited) > 0 || g.Unread
	for i, line := range g.Said {
		if i == maxGreen {
			out = append(out, fmt.Sprintf("  and %d lines more: 'lgs forma green %s' shows all", len(g.Said)-i, folder))
			break
		}
		if unsafe {
			line, _, _ = strings.Cut(line, " (forma spec")
		}
		out = append(out, "  "+tool.Line(line, maxText))
	}
	m := g.Missing
	// 'forma spec' may write over the specs: what no commit holds is lost.
	switch {
	case len(m.Specs) == 0:
	case len(g.Edited) > 0:
		out = append(out, tool.Line(strings.Join(g.Edited, ", "), maxText)+" in "+g.Folder+
			" holds changes that are not committed: commit them or put them back before the specs are written.")
	case g.Unread:
		out = append(out, "See in "+g.Folder+" that nothing under the specs is left uncommitted before they are written.")
	default:
		out = append(out, "Run a command of forma named above as 'lgs forma <command> "+folder+"'.")
	}
	if len(m.Records) > 0 {
		out = append(out, "Answer open questions and proposals with 'lgs forma queue --project "+Word(project)+"'.")
	}
	if len(m.Gaps) > 0 {
		out = append(out, "For a gap, change the design: open Claude Code in "+g.Folder+" and run /forma:gap-check.")
	}
	return strings.Join(out, "\n")
}

// Word is s as one word of a shell, quoted when it needs to be.
func Word(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '_' || r == '-' || r == '.' || r == '/' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// NoParts says of a design with no unit how it gets one.
func NoParts(project, folder string) string {
	name := Word(project)
	return "the design of " + tool.Quoted(project) + " has no part to build yet. Go on with its intake, 'lgs forma intake --project " + name +
		"'; or add what it should be with 'lgs forma drop --commit " + Word(folder) + " <file>' and then that"
}

// Uncommitted says how the design's uncommitted changes are kept.
func Uncommitted(folder string) string {
	f := Word(folder)
	return "the design has changes that are not committed: commit or restore them in " + folder +
		". See them with 'git -C " + f + " status'; to keep them: git -C " + f + " add -A && git -C " + f + " commit -m \"Keep the changes\""
}

// NoCommit says of a repository that nothing can be built from it yet, and how
// to change that.
func NoCommit(name, dir string) string {
	return name + " has no commit to build from in " + dir + ": make one with 'git -C " + Word(dir) +
		" commit --allow-empty --only -m \"Start the project\"', then run lgs build again"
}

// Current is how many of the selected units are built and current, and whether
// all are.
func (a Answer) Current() (done int, all bool) {
	for _, u := range a.Units {
		if slices.Contains(a.Selected, u.Unit) && u.Built.Holds() {
			done++
		}
	}
	return done, done == len(a.Selected)
}

// LeastBuildUSD is the least limit under which a build does anything: the money
// for its review and one turn.
const LeastBuildUSD = reviewHoldUSD + LeastUSD

// tooLow says why a limit of maxUSD does nothing of what a turn would, or "".
func tooLow(maxUSD float64, does string) string {
	least := LeastBuildUSD
	if maxUSD >= least-1e-9 {
		return ""
	}
	return fmt.Sprintf("the limit of %.2f USD %s nothing: %.2f USD of it is held back for the review, and a turn needs %.2f. "+
		"The least --max-cost that works is %.2f; --max-cost sets the limit, up to %.0f", maxUSD, does, reviewHoldUSD, LeastUSD, least, MostUSD)
}

// Ready says why the selected units that are not built cannot be built with a
// limit of maxUSD, or gives the repositories they are in. Nothing is written: a
// build is refused for it before it is started, and again by its plan.
func (a Answer) Ready(ctx context.Context, maxUSD float64) (kind, why string, in []Repository, err error) {
	repositories := map[string]Repository{}
	for _, r := range a.Repositories {
		repositories[r.Name] = r
	}
	units := map[string]*Unit{}
	for _, u := range a.Units {
		units[u.Unit] = u
	}
	used, todo := map[string]bool{}, 0
	for _, u := range a.Units {
		if !slices.Contains(a.Selected, u.Unit) || u.Built.Holds() {
			continue
		}
		todo++
		// It, and all it waits on: none may be in a repository that cannot be
		// built from.
		seen := map[string]bool{}
		for queue := []string{u.Unit}; len(queue) > 0; queue = queue[1:] {
			w := units[queue[0]]
			if w == nil || seen[w.Unit] {
				continue
			}
			seen[w.Unit] = true
			queue = append(queue, w.Waits...)
			if no := unusable(repositories, w.Repository); no != "" {
				if w != u {
					no = "it waits on " + w.Unit + ": " + no
				}
				return "repositories", u.Unit + ": " + no, nil, nil
			}
		}
		used[u.Repository] = true
	}
	for _, r := range a.Repositories {
		if !used[r.Name] {
			continue
		}
		if r.Base == "" {
			return "repositories", NoCommit(r.Name, r.Path), nil, nil
		}
		changed, err := Repo{Dir: r.Path}.Changed()
		if err != nil {
			return "", "", nil, err
		}
		if changed > 0 {
			return "dirty", fmt.Sprintf("%s has %s with changes that are not committed: commit or set them aside, then run lgs build again",
				r.Path, count(changed, "file")), nil, nil
		}
		if err := tool.CanCommit(ctx, r.Path); err != nil {
			return "repositories", err.Error(), nil, nil
		}
		in = append(in, r)
	}
	// A limit need not pay for every unit: it builds what it can. With
	// nothing to build, the review has all of it.
	if why := tooLow(maxUSD, "builds"); todo > 0 && why != "" {
		return "limit", why, nil, nil
	}
	return "", "", in, nil
}

// unusable says why nothing can be built in a repository, or "".
func unusable(repositories map[string]Repository, name string) string {
	switch r, known := repositories[name]; {
	case name == "":
		return "the project has several repositories and the design's placement.json does not say which one holds it"
	case known && r.Problem != "":
		return "the repository " + name + " cannot be built from: " + tool.Line(r.Problem, maxText)
	case !known || r.Path == "":
		return "the repository " + name + " is not on this machine"
	}
	return ""
}
