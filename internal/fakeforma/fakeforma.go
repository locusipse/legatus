// Package fakeforma stands in for the forma program in tests of a build. It
// answers `units`, `green`, `results`, `query`, `project list` and `link list` from a
// design kept in a file, and reads what is built from the commits of real
// repositories, as forma does. It checks no design and lints nothing.
package fakeforma

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Env names the design file, and makes a test binary be forma.
const Env = "LGS_FAKE_FORMA"

// A Design is the project the stand-in answers about.
type Design struct {
	ID, Name, Folder, Graph string
	Uncommitted             bool
	// NotGreen is what `green` answers as missing; nothing is when green.
	NotGreen []string
	// Open is the open questions that `green` answers as missing.
	Open         []string
	Repositories []Repository
	Units        []Unit              // in the order of the plan
	Nodes        map[string][]string // the units of a node, without what they require
	Unowned      []string
	Asked        []map[string]any // the records that query answers
}

// Repository is a repository of the project.
type Repository struct {
	Name, Path string
	// Problem is why it cannot be built from.
	Problem string
}

// Unit is a unit of the design.
type Unit struct {
	Name       string   `json:"unit"`
	ID         string   `json:"id"`
	Key        string   `json:"key"`
	Repository string   `json:"repository"`
	Path       string   `json:"path"`
	Language   string   `json:"language"`
	Waits      []string `json:"waits"`
	Evals      []Eval   `json:"evals"`
	Covers     []string `json:"covers"`
	Shared     []Eval   `json:"shared"`
	Spec       string   `json:"spec,omitempty"`
}

// Eval is an eval of a unit.
type Eval struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"`
	Text     string     `json:"text"`
	Method   string     `json:"method"`
	Commands [][]string `json:"commands,omitempty"`
	Why      string     `json:"why,omitempty"`
	Needs    []string   `json:"needs,omitempty"`
}

// Save writes the design to file.
func (d *Design) Save(t testing.TB, file string) {
	t.Helper()
	data, err := json.Marshal(d)
	if err == nil {
		err = os.WriteFile(file, data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Script writes a program in dir that is forma, on the design in file, and
// gives its path.
func Script(t testing.TB, dir, file string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "forma")
	line := "#!/bin/sh\n" + Env + "='" + file + "' exec '" + self + "' \"$@\"\n"
	if err := os.WriteFile(path, []byte(line), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// ResultsFile is where `results` keeps what it was last given, for the design
// in file.
func ResultsFile(file string) string { return file + ".results" }

// Main is the program.
func Main() int {
	code, err := answer(os.Getenv(Env), os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "forma:", err)
		return 2
	}
	return code
}

func answer(file string, args []string, out io.Writer) (int, error) {
	if slices.Contains(args, "-h") {
		return 0, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	var d Design
	if err := json.Unmarshal(data, &d); err != nil {
		return 0, err
	}
	enc := json.NewEncoder(out)
	switch {
	case len(args) >= 2 && args[0] == "project" && args[1] == "list":
		var repos []map[string]string
		for _, r := range d.Repositories {
			repos = append(repos, map[string]string{"name": r.Name, "path": r.Path})
		}
		return 0, enc.Encode([]map[string]any{{"id": d.ID, "name": d.Name, "folder": d.Folder, "repositories": repos}})
	case len(args) >= 2 && args[0] == "link" && args[1] == "list":
		if len(args) == 5 && args[4] != d.ID && args[4] != d.Name {
			return 0, fmt.Errorf("no project %q", args[4])
		}
		return 0, enc.Encode(map[string]any{"project": d.ID, "links": []any{}})
	case len(args) >= 3 && args[0] == "query" && args[2] == "status":
		return 0, enc.Encode(map[string]any{"nodes": append([]map[string]any{}, d.Asked...)})
	case len(args) == 4 && args[0] == "query" && args[2] == "record":
		i := slices.IndexFunc(d.Asked, func(a map[string]any) bool { return a["id"] == args[3] })
		if i < 0 {
			return 0, fmt.Errorf("no record %q", args[3])
		}
		return 0, enc.Encode(map[string]any{"records": d.Asked[i : i+1]})
	case len(args) >= 2 && args[0] == "change" && args[1] == "try":
		// Asked to try no change, forma refuses that.
		return 1, enc.Encode(map[string]any{"forma": "change", "version": 1, "refused": "edits", "why": "the change holds no edit and no link"})
	case len(args) >= 2 && args[0] == "green":
		missing := map[string]any{}
		if len(d.NotGreen) > 0 {
			missing["errors"] = d.NotGreen
		}
		var records []map[string]string
		for _, name := range d.Open {
			records = append(records, map[string]string{"name": name, "kind": "question"})
		}
		missing["records"] = records
		green, code := len(d.NotGreen)+len(d.Open) == 0, 0
		if !green {
			code = 1
		}
		if !slices.Contains(args, "--json") {
			said := append([]string{"the graph is not green:"}, d.NotGreen...)
			for _, name := range d.Open {
				said = append(said, "  open question: "+name)
			}
			_, err := fmt.Fprintln(out, strings.Join(said, "\n"))
			return code, err
		}
		return code, enc.Encode(map[string]any{"forma": "green", "version": 1, "graph": d.Graph, "green": green, "missing": missing})
	case len(args) == 3 && args[0] == "results":
		given, err := os.ReadFile(args[2])
		if err != nil {
			return 0, err
		}
		return 0, os.WriteFile(ResultsFile(file), given, 0o600)
	case len(args) >= 2 && args[0] == "units":
		return d.units(file, args[1:], enc)
	}
	return 0, fmt.Errorf("unknown command %q", strings.Join(args, " "))
}

func (d Design) units(file string, args []string, enc *json.Encoder) (int, error) {
	var node string
	specs := map[string]bool{}
	at := map[string]string{}
	for len(args) > 1 {
		switch args[0] {
		case "--node":
			node = args[1]
		case "--spec":
			specs[args[1]] = true
		case "--at":
			name, commit, _ := strings.Cut(args[1], "=")
			at[name] = commit
		default:
			return 0, fmt.Errorf("unknown flag %q", args[0])
		}
		args = args[2:]
	}
	selected := []string{}
	if node == "" {
		for _, u := range d.Units {
			selected = append(selected, u.Name)
		}
	} else {
		of, ok := d.Nodes[node]
		if !ok {
			return 1, enc.Encode(map[string]any{"forma": "units", "version": 1, "refused": "node", "why": "no node " + node})
		}
		want := map[string]bool{}
		for _, name := range of {
			want[name] = true
		}
		for i := len(d.Units) - 1; i >= 0; i-- {
			if u := d.Units[i]; want[u.Name] {
				selected = append(selected, u.Name)
				for _, w := range u.Waits {
					want[w] = true
				}
			}
		}
		slices.Reverse(selected)
	}
	repositories := []map[string]any{}
	records := map[string]map[string]built{}
	for _, r := range d.Repositories {
		listed := map[string]any{"name": r.Name, "path": r.Path, "head": "", "base": "", "from": "", "left": "", "last": 0}
		_, asked := at[r.Name]
		if asked && (r.Path == "" || r.Problem != "") {
			return 1, enc.Encode(map[string]any{"forma": "units", "version": 1, "refused": "repositories",
				"why": r.Name + " cannot be read at a commit"})
		}
		if r.Problem != "" {
			listed["problem"] = r.Problem
		} else if r.Path != "" {
			repo := repo{r.Path}
			head, base, from, left, last, err := repo.base()
			if err != nil {
				return 0, err
			}
			listed["head"], listed["base"], listed["from"], listed["left"], listed["last"] = head, base, from, left, last
			tip := base
			if at[r.Name] != "" {
				tip = at[r.Name]
			}
			if tip != "" {
				if records[r.Name], err = repo.records(tip); err != nil {
					return 0, err
				}
			}
		}
		repositories = append(repositories, listed)
	}
	type answered struct {
		Unit
		Built built `json:"built"`
	}
	units := []answered{}
	for _, u := range d.Units {
		b, had := records[u.Repository][u.ID]
		unreadable := !slices.ContainsFunc(d.Repositories, func(r Repository) bool { return r.Name == u.Repository && r.Path != "" && r.Problem == "" })
		switch {
		case unreadable:
			b.State = "unknown"
		case !had:
			b.State = "never"
		case b.key != u.Key:
			b.State = "changed"
		case len(b.Undone) > 0:
			b.State = "undone"
		default:
			b.State = "built"
		}
		if !specs[u.Name] {
			u.Spec = ""
		}
		units = append(units, answered{u, b})
	}
	var loaded json.RawMessage
	if data, err := os.ReadFile(ResultsFile(file)); err == nil {
		loaded = data
	}
	return 0, enc.Encode(map[string]any{"forma": "units", "version": 1,
		"project": map[string]any{"id": d.ID, "name": d.Name, "folder": d.Folder}, "graph": d.Graph, "committed": !d.Uncommitted,
		"repositories": repositories, "units": units, "selected": selected, "unowned": d.Unowned, "results": loaded})
}

type repo struct{ dir string }

// git runs a command that answers, and says code 1 as an error.
func (r repo) git(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	out, err := cmd.Output()
	return strings.TrimRight(string(out), "\r\n"), err
}

func (r repo) holds(in, of string) bool {
	_, err := r.git("merge-base", "--is-ancestor", of, in)
	return err == nil
}

const prefix = "forma/build-"

// base is what a build of the repository starts from, and the build branch
// that is left behind.
func (r repo) base() (head, base, from, left string, last int, err error) {
	// A checkout may have no commit, and its repository build branches.
	head, _ = r.git("rev-parse", "--verify", "-q", "HEAD^{commit}")
	out, err := r.git("for-each-ref", "--format=%(refname:strip=2)", "refs/heads/"+prefix+"*")
	if err != nil {
		return
	}
	var numbers []int
	for _, name := range strings.Fields(out) {
		if n, err := strconv.Atoi(strings.TrimPrefix(name, prefix)); err == nil {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	base = head
	if len(numbers) == 0 {
		return
	}
	last = numbers[len(numbers)-1]
	for _, n := range slices.Backward(numbers) {
		name := prefix + strconv.Itoa(n)
		tip, terr := r.git("rev-parse", "refs/heads/"+name)
		if terr != nil {
			err = terr
			return
		}
		if tip != head && r.holds(tip, head) {
			return head, tip, name, "", last, nil
		}
		if n == last && !r.holds(head, tip) {
			left = name
		}
	}
	return
}

// built is what the commits say of a unit.
type built struct {
	State   string   `json:"state"`
	Commit  string   `json:"commit"`
	Amended bool     `json:"amended"`
	Files   []string `json:"files"`
	Read    []string `json:"read"`
	Undone  []string `json:"undone"`
	Results []result `json:"results"`
	key     string
	earlier []string
}

type result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (r repo) records(tip string) (map[string]built, error) {
	out, err := r.git("log", "--no-show-signature", "--grep=^Forma-Unit: ", "--format=%x1e%H %T%n%B", tip, "--")
	if err != nil {
		return nil, err
	}
	records := map[string]built{}
	for _, entry := range strings.Split(out, "\x1e") {
		lines := strings.Split(entry, "\n")
		commit, tree, _ := strings.Cut(lines[0], " ")
		b, unit, made := built{Commit: commit}, "", ""
		for _, l := range lines[1:] {
			name, value, _ := strings.Cut(l, ": ")
			switch name {
			case "Forma-Unit":
				unit = value
			case "Forma-Key":
				b.key = value
			case "Forma-Tree":
				made = value
			case "Forma-Judged":
				if file, err := strconv.Unquote(value); err == nil {
					b.Read = append(b.Read, file)
				}
			case "Forma-Eval":
				id, status, _ := strings.Cut(value, " ")
				b.Results = append(b.Results, result{id, status})
			}
		}
		b.Amended = made != tree
		if latest, newer := records[unit]; newer {
			latest.earlier = append(latest.earlier, b.Commit)
			records[unit] = latest
		} else if unit != "" {
			records[unit] = b
		}
	}
	for unit, b := range records {
		if b.Files, b.Undone, err = r.wrote(append([]string{b.Commit}, b.earlier...), tip); err != nil {
			return nil, err
		}
		records[unit] = b
	}
	return records, nil
}

type change struct{ path, status string }

func (r repo) diff(from, to string) ([]change, error) {
	out, err := r.git("diff-tree", "-r", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(out, "\x00")
	var list []change
	for i := 0; i+1 < len(parts); i += 2 {
		if fields := strings.Fields(parts[i]); len(fields) == 5 {
			list = append(list, change{parts[i+1], fields[4]})
		}
	}
	return list, nil
}

func (r repo) Diff(from, to string) (map[string]string, error) {
	list, err := r.diff(from, to)
	out := map[string]string{}
	for _, c := range list {
		out[c.path] = c.status
	}
	return out, err
}

// wrote reads the commits that built a unit, the latest first: every file they
// added, changed or removed, and those of them whose change is gone at tip, or
// is as it was before. What the latest build of a file did is what counts, and
// a change that was gone already when the unit was last built is not held
// against it.
func (r repo) wrote(commits []string, tip string) (files, undone []string, err error) {
	seen := map[string]bool{}
	for i, commit := range commits {
		made, err := r.diff(commit+"^", commit)
		if err != nil {
			return nil, nil, err
		}
		since, err := r.Diff(commit, tip)
		if err != nil {
			return nil, nil, err
		}
		before, err := r.Diff(commit+"^", tip)
		if err != nil {
			return nil, nil, err
		}
		var atLatest, beforeAtLatest map[string]string
		if i > 0 {
			if atLatest, err = r.Diff(commit, commits[0]); err != nil {
				return nil, nil, err
			}
			if beforeAtLatest, err = r.Diff(commit+"^", commits[0]); err != nil {
				return nil, nil, err
			}
		}
		for _, c := range made {
			if seen[c.path] {
				continue
			}
			seen[c.path] = true
			files = append(files, c.path)
			if c.status == "D" || i > 0 && (atLatest[c.path] == "D" || beforeAtLatest[c.path] == "") {
				continue
			}
			if how, ok := since[c.path]; ok && (how == "D" || before[c.path] == "") {
				undone = append(undone, c.path)
			}
		}
	}
	return files, undone, nil
}
