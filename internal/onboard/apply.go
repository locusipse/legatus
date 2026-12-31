package onboard

// Applying a plan: forma makes the projects and keeps each requirement. Each
// part is looked for before it is made, so that a plan applied again, or one
// cut short at any point, goes on with no duplicate.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// Tools are the programs the work asks.
type Tools struct {
	Forma  string
	Planar string // "" when there is none
	Home   string // the Legatus home
}

// The states of an extraction that was chosen.
const (
	Pending = "pending" // not started
	Started = "started" // forma extract was started, and its end is not known
)

// Extraction is one that was chosen and has not ended. It is on the record from
// the approval on, so that a later plan does not lose it.
type Extraction struct {
	Name string `json:"name"`
	ID   string `json:"id"` // "" until the project is made
	// Dirs are, until then, the repositories that tell which project it is.
	Dirs  []string `json:"dirs,omitempty"`
	USD   float64  `json:"max_cost_usd"`
	State string   `json:"state"`
}

// Record is what was approved for a folder and how far it came.
type Record struct {
	Folder string `json:"folder"`
	Asked  string `json:"asked"` // names what was approved
	Plan   Plan   `json:"plan"`
	Choice Choice `json:"choice"`
	// Done says that the whole plan was carried out, as far as it can be.
	Done    bool         `json:"done"`
	Result  Result       `json:"result"`
	Extract []Extraction `json:"extract"`
	// Applied counts the times a plan was carried out whole.
	Applied int `json:"applied"`
	// Ran are the projects whose extraction was started for this plan: the
	// plan starts none twice.
	Ran []string `json:"ran"`
	// Noted and Refused are what a plan that is being carried out has tried,
	// so that the next step does not try it again: a requirement's note, by
	// the IDs of its two projects, with why it was not kept, or ""; and a
	// project that could not be made, with why. Both are empty once the plan
	// was carried out whole.
	Noted   map[string]string `json:"noted,omitempty"`
	Refused map[string]string `json:"refused,omitempty"`
	// Spent is what proposing this plan cost, of the choice's limit.
	Spent float64 `json:"spent_usd"`
}

func (t Tools) file(folder string) string {
	return filepath.Join(t.Home, "work", "onboard", tool.Digest(folder)+".json")
}

// Load returns the record of a folder, or an empty one.
func (t Tools) Load(folder string) (Record, error) {
	r := Record{Folder: folder}
	data, err := os.ReadFile(t.file(folder))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	if err != nil {
		return Record{Folder: folder}, fmt.Errorf("read what was done for %s: %w", folder, err)
	}
	return r, nil
}

// left says that something of an approved plan is still to be done.
func (r Record) left() bool {
	return r.Asked != "" && !r.Done || slices.ContainsFunc(r.Extract, func(e Extraction) bool { return e.State == Pending })
}

// RecordedAs is the path under which something is left to do for folder: folder
// itself, or other text that names the same one, as another letter case does on
// a disk that ignores it.
func (t Tools) RecordedAs(folder string) (string, error) {
	r, err := t.Load(folder)
	if err != nil || r.left() {
		return folder, err
	}
	dir := filepath.Dir(t.file(folder))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return folder, nil
	} else if err != nil {
		return folder, fmt.Errorf("read what was done: %w", err)
	}
	for _, e := range entries {
		var other Record
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		// One that cannot be read says nothing of which folder it is for.
		if filepath.Ext(e.Name()) == ".json" && err == nil && json.Unmarshal(data, &other) == nil &&
			other.left() && tool.SameFile(other.Folder, folder) {
			return other.Folder, nil
		}
	}
	return folder, nil
}

// Save writes the record.
func (t Tools) Save(r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	file := t.file(r.Folder)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, data, 0o600)
}

func (t Tools) forma(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := tool.Run(ctx, stdin, t.Forma, args...)
	if err != nil {
		return out, fmt.Errorf("forma %s: %w", args[0], err)
	}
	return out, nil
}

// Projects lists the projects forma has.
func (t Tools) Projects(ctx context.Context) ([]Project, error) {
	// It prints the list when a project cannot be read.
	out, err := tool.Run(ctx, nil, t.Forma, "project", "list", "--json")
	var list []Project
	if json.Unmarshal(out, &list) != nil {
		if err == nil {
			err = errors.New("unrecognized answer")
		}
		return nil, fmt.Errorf("forma project list: %w", err)
	}
	return list, nil
}

// Facts reads the folder as it is now.
func (t Tools) Facts(ctx context.Context, folder string) (*Facts, error) {
	projects, err := t.Projects(ctx)
	if err != nil {
		return nil, err
	}
	return Read(ctx, folder, projects)
}

// Made is a project a plan made or added to.
type Made struct {
	Name         string   `json:"name"`
	ID           string   `json:"id"`
	Repositories []string `json:"repositories"`
}

// Failed is what of a plan could not be made.
type Failed struct {
	Project string `json:"project"`
	Why     string `json:"why"`
}

// Result is what carrying out a plan did.
type Result struct {
	Made   []Made   `json:"made"`
	Failed []Failed `json:"failed"`
	Links  []string `json:"links"`
	Notes  []string `json:"notes"`
}

// Lacking words what of a plan is not there.
func (r Result) Lacking() string {
	var out []string
	for _, f := range r.Failed {
		out = append(out, fmt.Sprintf("Not made, %s: %s", tool.Quoted(f.Project), f.Why))
	}
	for _, l := range r.Links {
		if strings.HasPrefix(l, notKept) {
			out = append(out, l)
		}
	}
	return strings.Join(append(out, r.Notes...), "\n")
}

const notKept = "Not kept, "

// Summary words a result.
func (r Result) Summary(c Choice) string {
	var b strings.Builder
	n := len(r.Made)
	fmt.Fprintf(&b, "%d projects made.", n)
	for _, m := range r.Made {
		quoted := make([]string, len(m.Repositories))
		for i, p := range m.Repositories {
			quoted[i] = tool.Quoted(p)
		}
		fmt.Fprintf(&b, "\n%s (%s): %s", tool.Quoted(m.Name), m.ID, strings.Join(quoted, ", "))
	}
	for _, f := range r.Failed {
		fmt.Fprintf(&b, "\nNot made, %s: %s", tool.Quoted(f.Project), f.Why)
	}
	for _, l := range r.Links {
		b.WriteString("\n" + l)
	}
	for _, note := range append(slices.Clone(r.Notes), c.Notes...) {
		b.WriteString("\n" + note)
	}
	return b.String()
}

// Approved is a proposal the person approved, with their choice.
type Approved struct {
	Folder string `json:"folder"`
	Digest string `json:"digest"` // of the facts that were shown
	Reply  Reply  `json:"reply"`
	Words  string `json:"words"`
	Limits        // as shown; Words may lower the limit
}

// stepLasts is how long one call of Apply goes on: a step is given five
// minutes, and hundreds of repositories take longer.
var stepLasts = 3 * time.Minute

// finishLasts is how long Finish holds the lock at once, so that the step of
// another folder's run, or of a repair, waits less than it is given.
var finishLasts = time.Minute

// readWaits is how long a read waits for a change that still runs: longer than
// one call of Apply goes on, and short enough that the step, which is given
// five minutes, can still read and answer.
var readWaits = stepLasts + 30*time.Second

// Apply is what a step answers about applying.
type Apply struct {
	Applied bool `json:"applied"`
	// More says that the plan is not carried out whole yet: ask again.
	More bool `json:"more,omitempty"`
	// With More, how far the plan is carried out.
	progress
	Why string `json:"why,omitempty"` // when nothing was applied
	Result
	Summary string `json:"summary"`
}

// progress is how many of the plan's projects are made, and at how many of
// its requirements the notes were looked at.
type progress struct {
	Count int `json:"count"`
	Of    int `json:"of"`
	Noted int `json:"noted"`
	Links int `json:"noted_of"`
}

// lockFile is held by whoever changes projects.
func (t Tools) lockFile() string { return filepath.Join(t.Home, "work", "apply.lock") }

func (t Tools) exclusive(ctx context.Context, change func(context.Context) error) error {
	return tool.Exclusive(ctx, t.lockFile(), change)
}

// Apply carries out an approved proposal. Asked again, it goes on from where
// it came.
func (t Tools) Apply(ctx context.Context, a Approved) (Apply, error) {
	var out Apply
	until := time.Now().Add(stepLasts)
	err := t.exclusive(ctx, func(ctx context.Context) error {
		record, err := t.Load(a.Folder)
		if err != nil {
			return err
		}
		asked := tool.Digest(a)
		if record.Asked != asked {
			facts, err := t.Facts(ctx, a.Folder)
			if err != nil {
				return err
			}
			if facts.Digest() != a.Digest {
				out.Why = "the repositories or the projects changed since the plan was shown; nothing was changed"
				return nil
			}
			plan, err := facts.Plan(a.Reply)
			if err == nil {
				var choice Choice
				if choice, err = Select(plan, a.Words, a.Limits); err == nil {
					// What was approved before and is not carried out yet, or
					// was chosen and has not started, stays so.
					if !record.Done {
						for _, old := range record.Plan.Links {
							if !slices.ContainsFunc(plan.Links, func(l Link) bool { return l.From == old.From && l.To == old.To }) {
								plan.Links = append(plan.Links, old)
							}
						}
					}
					record = Record{Folder: a.Folder, Asked: asked, Plan: plan, Choice: choice,
						Extract: approvedExtractions(record.Extract, plan, choice),
						Applied: record.Applied, Spent: a.Spent}
				}
			}
			if err != nil {
				out.Why = err.Error()
				return nil
			}
			if err := t.Save(record); err != nil {
				return err
			}
		}
		// Also when it was done before: a part may have been removed since, and
		// what is there is not made again.
		more, far, err := t.carry(ctx, &record, until)
		if err != nil || more {
			out = Apply{Applied: true, More: more, progress: far}
			return err
		}
		out = Apply{Applied: true, Result: record.Result, Summary: record.Result.Summary(record.Choice)}
		return nil
	})
	return out, err
}

// Finish carries out what is left of the plan last approved for folder, with
// no model: it reports whether there was anything left.
func (t Tools) Finish(ctx context.Context, folder string) (Record, bool, error) {
	var record Record
	did := false
	for {
		more := false
		err := t.exclusive(ctx, func(ctx context.Context) error {
			var err error
			if record, err = t.Load(folder); err != nil || record.Asked == "" || record.Done {
				return err
			}
			if !did {
				// What was refused is tried again. The notes that are kept
				// are not looked at again.
				record.Refused = nil
				maps.DeleteFunc(record.Noted, func(_, why string) bool { return why != "" })
			}
			did = true
			more, _, err = t.carry(ctx, &record, time.Now().Add(finishLasts))
			return err
		})
		if err != nil || !more {
			return record, did, err
		}
		// Whoever waits for the lock takes it.
		time.Sleep(200 * time.Millisecond)
	}
}

// carry makes what of the plan is not there yet and records it. A project
// that cannot be made does not stop the others. Past until, when it is set, it
// leaves the rest for another call, having tried at least one thing that no
// call before it had: more says so, and far how far the plan is.
func (t Tools) carry(ctx context.Context, record *Record, until time.Time) (more bool, far progress, err error) {
	result := Result{Made: []Made{}, Failed: []Failed{}, Links: []string{}, Notes: []string{}}
	// Set while this goes on, so that a kill leaves it to be finished.
	record.Done = false
	if record.Noted == nil {
		record.Noted = map[string]string{}
	}
	if record.Refused == nil {
		record.Refused = map[string]string{}
	}
	far = progress{Of: len(record.Plan.Projects), Links: len(record.Plan.Links)}
	unkept, tried := false, false
	ids := map[string]Project{}
	projects, err := t.Projects(ctx)
	if err != nil {
		return false, far, err
	}
	// What is saved is enough for another call to go on from here.
	var saved time.Time
	save := func() error {
		saved = time.Now()
		return t.Save(*record)
	}
	// A kill loses what was tried since the last save, which is looked at
	// again. Saving after each would write a large record thousands of times.
	saveNow := func() error {
		if time.Since(saved) < 2*time.Second {
			return nil
		}
		return save()
	}
	stopped := func() error {
		if tool.Stopped(ctx) {
			return errors.Join(errors.New("it was stopped; what was made stays, and 'lgs .' goes on from it"), save())
		}
		return nil
	}
	late := func() bool { return tried && !until.IsZero() && time.Now().After(until) }
	if err := save(); err != nil {
		return false, far, err
	}
	failed := map[string]error{}
	for i, p := range record.Plan.Projects {
		if err := stopped(); err != nil {
			return false, far, err
		}
		if why, ok := record.Refused[p.Name]; ok {
			failed[p.Name] = errors.New(why)
			continue
		}
		if late() {
			far.Count = i - len(failed)
			return true, far, save()
		}
		ran, err := t.make(ctx, p, projects)
		tried = tried || ran || err != nil
		if err != nil {
			// A stop is told once, so it is obeyed here. A command that an
			// interrupt ended refused nothing.
			if err := stopped(); err != nil {
				return false, far, err
			}
			failed[p.Name] = err
			record.Refused[p.Name] = tool.Line(err.Error(), 600)
			if err := saveNow(); err != nil {
				return false, far, err
			}
		}
	}
	// One listing tells what all of that made: it takes longer the more
	// projects there are.
	if projects, err = t.Projects(ctx); err != nil {
		return false, far, err
	}
	for _, p := range record.Plan.Projects {
		var made Project
		m := Made{Repositories: []string{}}
		for _, repo := range p.Members {
			i := slices.IndexFunc(projects, func(x Project) bool { return x.Name == p.Name && holds(x, repo.Dir) })
			if i >= 0 {
				made = projects[i]
				m.Repositories = append(m.Repositories, repo.Path)
			} else if failed[p.Name] == nil {
				failed[p.Name] = fmt.Errorf("forma does not list the repository %s it took", tool.Quoted(repo.Path))
			}
		}
		if err := failed[p.Name]; err != nil {
			result.Failed = append(result.Failed, Failed{p.Name, tool.Line(err.Error(), 600)})
		}
		if made.ID != "" {
			ids[p.Name] = made
			m.Name, m.ID = made.Name, made.ID
			result.Made = append(result.Made, m)
		}
	}
	find := func(name string) (Project, bool) {
		if p, ok := ids[name]; ok {
			return p, true
		}
		// A requirement of or by a project that was there and gains nothing.
		if slices.ContainsFunc(record.Plan.Projects, func(p Planned) bool { return p.Name == name }) {
			return Project{}, false
		}
		i := slices.IndexFunc(projects, func(p Project) bool { return p.Name == name })
		if i < 0 {
			return Project{}, false
		}
		return projects[i], true
	}
	far.Count = len(result.Made)
	for _, l := range record.Plan.Links {
		if err := stopped(); err != nil {
			return false, far, err
		}
		from, okFrom := find(l.From)
		to, okTo := find(l.To)
		words := fmt.Sprintf("%s requires %s", tool.Quoted(l.From), tool.Quoted(l.To))
		if !okFrom || !okTo {
			far.Noted++
			result.Links = append(result.Links, notKept+words+": a project of the two was not made")
			continue
		}
		key := from.ID + " " + to.ID
		why, looked := record.Noted[key]
		if !looked {
			if late() {
				return true, far, save()
			}
			err := t.keep(ctx, from, to, l)
			tried = true
			if err != nil {
				if err := stopped(); err != nil {
					return false, far, err
				}
				why = tool.Line(err.Error(), 600)
			}
			record.Noted[key] = why
			if err := saveNow(); err != nil {
				return false, far, err
			}
		}
		far.Noted++
		if why != "" {
			unkept = true
			result.Links = append(result.Links, notKept+words+": "+why)
			continue
		}
		result.Links = append(result.Links, "Kept in "+tool.Quoted(l.From)+" as a note: "+words+", "+l.source())
	}
	if n := t.unregistered(ctx, result.Made); n != "" {
		result.Notes = append(result.Notes, n)
	}
	chosen := []Extraction{}
	for _, name := range record.Choice.Names {
		p, ok := ids[name]
		if !ok {
			continue
		}
		e := Extraction{Name: p.Name, ID: p.ID, USD: record.Choice.USD[name], State: Pending}
		if !slices.Contains(record.Ran, p.ID) {
			chosen = append(chosen, e)
		} else if !slices.ContainsFunc(record.Extract, func(x Extraction) bool { return x.ID == p.ID }) {
			result.Notes = append(result.Notes, fmt.Sprintf("the extraction of %s was started for this plan and is not started again; to run it: lgs forma %s",
				tool.Quoted(p.Name), strings.Join(e.Command(), " ")))
		}
	}
	// What was chosen before and has not ended stays on the record, also a
	// project that could not be made yet.
	for _, old := range record.Extract {
		if slices.ContainsFunc(chosen, func(e Extraction) bool { return e.Name == old.Name || e.ID == old.ID }) {
			continue
		}
		if old.ID == "" {
			i := slices.IndexFunc(projects, func(p Project) bool {
				return p.Name == old.Name && slices.ContainsFunc(old.Dirs, func(dir string) bool { return holds(p, dir) })
			})
			switch {
			case i >= 0:
				old.ID, old.Dirs = projects[i].ID, nil
			case !slices.ContainsFunc(old.Dirs, func(dir string) bool {
				return !slices.ContainsFunc(projects, func(p Project) bool { return holds(p, dir) })
			}):
				result.Notes = append(result.Notes, fmt.Sprintf("%s is no longer chosen for extraction: its repositories are in other projects",
					tool.Quoted(old.Name)))
				continue
			}
		}
		chosen = append(chosen, old)
	}
	chosen, cut := fit(chosen, record.Choice.Max-record.Spent)
	result.Notes = append(result.Notes, cut...)
	record.Result, record.Extract, record.Done = result, chosen, !unkept
	record.Noted, record.Refused = nil, nil
	record.Applied++
	return false, far, save()
}

// approvedExtractions is what is chosen once a plan is approved: its choice,
// of projects that are not made yet, and what earlier choices left.
func approvedExtractions(old []Extraction, plan Plan, choice Choice) []Extraction {
	out := []Extraction{}
	dirs := map[string][]string{}
	for _, p := range plan.Projects {
		for _, m := range p.Members {
			dirs[p.Name] = append(dirs[p.Name], m.Dir)
		}
		if slices.Contains(choice.Names, p.Name) {
			out = append(out, Extraction{Name: p.Name, Dirs: dirs[p.Name], USD: choice.USD[p.Name], State: Pending})
		}
	}
	for _, e := range old {
		if slices.ContainsFunc(out, func(x Extraction) bool { return x.Name == e.Name }) {
			continue
		}
		if e.ID == "" {
			e.Dirs = append(slices.Clone(e.Dirs), dirs[e.Name]...)
			slices.Sort(e.Dirs)
			e.Dirs = slices.Compact(e.Dirs)
		}
		out = append(out, e)
	}
	return out
}

// holds reports whether the project has the repository at dir.
func holds(p Project, dir string) bool {
	mine, err := os.Stat(dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(p.Repositories, func(r struct {
		Name   string `json:"name"`
		Remote string `json:"remote"`
		Path   string `json:"path"`
	}) bool {
		st, err := os.Stat(r.Path)
		return r.Path != "" && err == nil && os.SameFile(st, mine)
	})
}

// make makes the project, or adds to it what it lacks, and reports whether it
// asked forma to. have is forma's listing from before: it is not read again
// after each command.
func (t Tools) make(ctx context.Context, p Planned, have []Project) (ran bool, err error) {
	ref := p.ID
	var lacking []Member
	for _, m := range p.Members {
		i := slices.IndexFunc(have, func(x Project) bool { return holds(x, m.Dir) })
		if i < 0 {
			lacking = append(lacking, m)
			continue
		}
		if x := have[i]; x.Name != p.Name || p.ID != "" && x.ID != p.ID {
			return false, fmt.Errorf("repository %s is in project %s", tool.Quoted(m.Path), tool.Quoted(x.Name))
		}
		ref = have[i].ID
	}
	for _, m := range lacking {
		var err error
		if ref == "" {
			_, err = t.forma(ctx, nil, "project", "new", "--name", p.Name, "--as", m.As, m.Dir)
			ref = p.Name // forma takes a name for a project, and this one is new
		} else {
			_, err = t.forma(ctx, nil, "project", "add", "--as", m.As, ref, m.Dir)
		}
		if err != nil {
			return true, fmt.Errorf("repository %s: %w", tool.Quoted(m.Path), err)
		}
	}
	return len(lacking) > 0, nil
}

// keep records in from's graph that it requires to, as a drop: forma has no
// command that links two projects before the required one exposes an item.
func (t Tools) keep(ctx context.Context, from, to Project, l Link) error {
	name := dropName(to.Name)
	id := func() (string, error) {
		out, err := t.forma(ctx, nil, "query", from.Folder, "inbox")
		if err != nil {
			return "", err
		}
		var inbox struct {
			Inbox []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"inbox"`
		}
		if err := json.Unmarshal(out, &inbox); err != nil {
			return "", fmt.Errorf("unrecognized answer of forma query: %w", err)
		}
		for _, x := range inbox.Inbox {
			if x.Name == name {
				return x.ID, nil
			}
		}
		return "", nil
	}
	drop, err := id()
	if err != nil {
		return err
	}
	if drop == "" {
		text := fmt.Sprintf("This project requires the project %s (%s).\n\nSource: %s.\n\nNo link records this yet: forma links a node to an item "+
			"the other project exposes, and it exposed none when this was written. Once it does, 'lgs forma link add <node> %s <item>' records the link.\n",
			tool.Quoted(to.Name), to.ID, l.source(), to.ID)
		_, err := t.forma(ctx, []byte(text), "drop", "--name", name, from.Folder, "-")
		if err != nil {
			// One that was taken into the graph is not in the inbox.
			if strings.Contains(err.Error(), "is already used by") {
				return nil
			}
			return err
		}
		if drop, err = id(); err != nil {
			return err
		}
		if drop == "" {
			return errors.New("forma does not list the drop it took")
		}
	}
	return commitNote(ctx, from.Folder, filepath.Join("graph", drop), "Record that this project requires "+to.Name)
}

// dropName is the name of the drop that says a project is required. Forma
// takes no dot in it; the digest keeps "a.b" and "a-b" apart.
func dropName(project string) string {
	name := "requires-" + strings.ReplaceAll(project, ".", "-")
	if strings.Contains(project, ".") {
		name += "-" + tool.Digest(project)[:8]
	}
	return name
}

// commitNote commits the files of the drop's folder that HEAD lacks: forma
// drop commits nothing, and an extract refuses a graph that is not committed.
// They are added also where git ignores them, as forma adds what it writes.
func commitNote(ctx context.Context, repo, node, message string) error {
	entries, err := os.ReadDir(filepath.Join(repo, node))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // taken into the graph
	} else if err != nil {
		return err
	}
	held, err := tool.Git(ctx, repo, "ls-tree", "-r", "--name-only", "HEAD", "--", node)
	if err != nil {
		return err
	}
	var missing []string
	for _, e := range entries {
		file := filepath.ToSlash(filepath.Join(node, e.Name()))
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") && !slices.Contains(strings.Split(held, "\n"), file) {
			missing = append(missing, file)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if _, err := tool.Git(ctx, repo, append([]string{"add", "-f", "--"}, missing...)...); err != nil {
		return err
	}
	_, err = tool.Git(ctx, repo, append([]string{"commit", "--quiet", "-m", message, "--"}, missing...)...)
	return err
}

// unregistered says which of the projects planar's registry does not have.
func (t Tools) unregistered(ctx context.Context, made []Made) string {
	if t.Planar == "" {
		return "planar is not installed: the projects are in forma's home only"
	}
	out, err := tool.Run(ctx, nil, t.Planar, "project", "list", "--json")
	var registry struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if err != nil || json.Unmarshal(out, &registry) != nil {
		return "planar's registry could not be read: check that it lists the projects with 'lgs planar project list'"
	}
	var missing []string
	for _, m := range made {
		if !slices.ContainsFunc(registry.Projects, func(p struct {
			ID string `json:"id"`
		}) bool {
			return p.ID == m.ID
		}) {
			missing = append(missing, tool.Quoted(m.Name))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "not in planar's registry: " + strings.Join(missing, ", ")
}
