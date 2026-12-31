package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/manifest"
)

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// lockNotice is how long holdConfig waits for the lock before it says so.
var lockNotice = time.Second

// holdConfig takes the lock that Forma, Planar and lgs take before they write
// a settings file, on the folder of the file that p names or leads to, and says
// which file that is. Read it only once the lock is held. A wait that lasts is
// said, since it can come half way through an install.
func (in *Installer) holdConfig(p string) (file string, release func(), err error) {
	if file, err = atomicfile.Target(p); err != nil {
		return "", nil, err
	}
	said := make(chan struct{})
	waiting := time.AfterFunc(lockNotice, func() {
		defer close(said)
		in.say("waiting to write %s: another program holds the lock of %s", p, filepath.Dir(file))
	})
	release, err = atomicfile.Lock(file)
	// Not to write to the log at the same time as what follows.
	if !waiting.Stop() {
		<-said
	}
	return file, release, err
}

// An entry is one of lgs's tables in Centurion's config.toml that lists a
// folder of workflows, and whether an install is to have it.
type entry struct {
	kind, label, path string
	wanted            bool
	what              string // what it is for, in a message
}

func (e entry) name() string { return fmt.Sprintf("[%s.%q]", e.kind, e.label) }

// entries are the tables of an install that ships the workflows of ships, one
// for each folder of workflows.
func (in *Installer) entries(ships map[string]bool) []entry {
	var out []entry
	for _, tool := range folders.Tools {
		out = append(out, entry{folders.WorkflowFolder, folders.Label(tool), folders.Path(in.Home, tool), ships[tool], "the workflows of " + tool})
	}
	return out
}

// formaNow is the name, in the folder of temporary files, of lgs's copy of what
// the new forma writes.
const formaNow = "forma-now"

// formaHome is the entry for the folder forma writes its workflows into. It is
// wanted unless a table that is not of lgs lists the folder already.
func (in *Installer) formaHome(text string, wanted bool) entry {
	e := entry{folders.WorkflowFolder, folders.Label("forma-home"), in.path("forma", "workflows"), false, "the workflows forma writes"}
	e.wanted = wanted && isFile(filepath.Join(e.path, folders.File))
	for label, path := range folders.Paths(text, e.kind) {
		if label != e.label && resolved(path) == resolved(e.path) {
			e.wanted = false
		}
	}
	return e
}

// keepsNoFormaTable says whether release rel is from before lgs kept the table
// of Forma's folder, so that its lgs leaves a newer one's standing.
func keepsNoFormaTable(rel string) bool { return !older("2027.1.1", rel) }

// unlistFormaHome takes lgs's table of Forma's folder out of Centurion's
// config.toml and returns what puts it back. A table of the person's stays.
func (in *Installer) unlistFormaHome() (relist func() error, err error) {
	relist = func() error { return nil }
	p := in.path("centurion", "config.toml")
	if !isFile(p) {
		return relist, nil
	}
	kind, label := folders.WorkflowFolder, folders.Label("forma-home")
	var was, now string
	err = in.editConfig(p, func(text string) string {
		next, err := folders.Remove(text, kind, label)
		if err != nil {
			in.say("left %s as it is for the workflows forma writes: %v", p, err)
			return text
		}
		was, now = text, next
		return next
	})
	if err != nil || was == now {
		return relist, err
	}
	undo := []change{{kind, label, tableOf(was, kind, label), table{folders.Grant{Kind: kind, Label: label}, false}}}
	return func() error { return in.putBack(p, was, now, undo) }, nil
}

// editConfig writes what edit makes of the settings file at p, under its lock.
func (in *Installer) editConfig(p string, edit func(string) string) error {
	file, release, err := in.holdConfig(p)
	if err != nil {
		return err
	}
	defer release()
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	old, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if text := edit(string(old)); text != string(old) {
		return atomicfile.Write(file, []byte(text), st.Mode().Perm())
	}
	return nil
}

// resolved is where p leads, or p itself while it is not there.
func resolved(p string) string {
	if to, err := filepath.EvalSymlinks(p); err == nil {
		return to
	}
	return p
}

// A table is one of lgs's tables as the file holds it: of a folder of
// workflows its path, of a grant all of it.
type table struct {
	grant  folders.Grant
	listed bool
}

func tableOf(text, kind, label string) table {
	if kind == folders.WorkflowFolder {
		path, listed := folders.Get(text, kind, label)
		return table{folders.Grant{Kind: kind, Label: label, Path: path}, listed}
	}
	for _, g := range folders.Grants(text) {
		if g.Kind == kind && g.Label == label {
			return table{g, true}
		}
	}
	return table{}
}

// put returns text with the table as t has it.
func put(text, kind, label string, t table) (string, error) {
	switch {
	case kind == folders.WorkflowFolder && t.listed:
		return folders.Set(text, kind, label, t.grant.Path)
	case kind == folders.WorkflowFolder:
		return folders.Remove(text, kind, label)
	case t.listed:
		return folders.SetGrant(text, t.grant)
	}
	return folders.RemoveGrant(text, kind, label)
}

// A change is what listFolders did to one table.
type change struct {
	kind, label string
	was, now    table
}

// listFolders writes into Centurion's config.toml the tables of an install that
// ships the workflows of ships and allows what of allows, and removes the
// others of lgs, but for the grants of the release before. It returns how to
// undo that. A table it cannot write is reported by Check; it does not fail
// the run.
func (in *Installer) listFolders(ships map[string]bool, of granted) (undo func() error, err error) {
	undo = func() error { return nil }
	p := in.path("centurion", "config.toml")
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return undo, nil
	} else if err != nil {
		return undo, err
	}
	var was, text string
	var changes []change
	err = in.editConfig(p, func(old string) string {
		was, text = old, old
		set := func(kind, label string, t table, what string) {
			next, err := put(text, kind, label, t)
			if err != nil {
				in.say("left %s as it is for %s: %v", p, what, err)
				return
			}
			if next != text {
				changes = append(changes, change{kind, label, tableOf(text, kind, label), tableOf(next, kind, label)})
			}
			text = next
		}
		// A Forma that cannot be read keeps the entry it has.
		_, has := folders.Get(text, folders.WorkflowFolder, folders.Label("forma-home"))
		for _, e := range append(in.entries(ships), in.formaHome(text, of.formaWrote || has && slices.Contains(of.unread, "forma"))) {
			set(e.kind, e.label, table{folders.Grant{Kind: e.kind, Label: e.label, Path: e.path}, e.wanted}, e.what)
		}
		for _, g := range folders.Grants(text) {
			if !of.keeps(g) {
				set(g.Kind, g.Label, table{}, "what an earlier install allowed")
			}
		}
		for _, g := range of.now {
			set(g.Kind, g.Label, table{g, true}, "what "+g.Workflow+" is allowed")
		}
		return text
	})
	if err != nil || len(changes) == 0 {
		return undo, err
	}
	return func() error { return in.putBack(p, was, text, changes) }, nil
}

// putBack undoes the changes listFolders made to the file at p, which held old
// before and written after. What others wrote since stays: only the tables lgs
// changed, and that are still as lgs left them, are put back, and the others
// are named.
func (in *Installer) putBack(p, old, written string, changes []change) error {
	file, release, err := in.holdConfig(p)
	if err != nil {
		return err
	}
	defer release()
	st, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	text := string(data)
	if text == written {
		return atomicfile.Write(file, []byte(old), st.Mode().Perm())
	}
	var errs []error
	for _, c := range changes {
		if tableOf(text, c.kind, c.label) != c.now {
			in.say("left [%s.%q] in %s as it is: it was changed meanwhile", c.kind, c.label, p)
			continue
		}
		if c.was.listed && c.was.grant.Path == "" {
			errs = append(errs, fmt.Errorf("put %s back in %s: it named no path before; remove the path line by hand", c.label, p))
			continue
		}
		next, err := put(text, c.kind, c.label, c.was)
		if err != nil {
			errs = append(errs, fmt.Errorf("put %s back in %s: %w", c.label, p, err))
			continue
		}
		text = next
	}
	if text != string(data) {
		errs = append(errs, atomicfile.Write(file, []byte(text), st.Mode().Perm()))
	}
	return errors.Join(errs...)
}

// listing is what `centurion workflow list --json` prints, format
// centurion.workflows.v1.
type listing struct {
	Format  string
	Folders []struct {
		Entry    string
		Problems []string
	}
	Workflows []struct {
		Name     *string
		Path     string
		Entry    string
		Problems []string
	}
}

// verifyFolders returns what is wrong with the tables of lgs and the folders of
// workflows: a table that is missing or points elsewhere, and a workflow with a
// problem.
func (in *Installer) verifyFolders(ctx context.Context, m manifest.Manifest, centurion bool) []string {
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	var ships []string
	for _, c := range m.Components {
		for _, n := range c.Share {
			if slices.Contains(folders.Tools, n) && isFile(in.path("share", folders.Share(n), folders.File)) {
				ships = append(ships, n)
			}
		}
	}
	p := in.path("centurion", "config.toml")
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		add("cannot read %s: %v", p, err)
		return problems
	}
	shipped := map[string]bool{}
	for _, tool := range ships {
		shipped[tool] = true
	}
	problems = append(problems, in.verifyGrants(ctx, m, shipped, string(data), centurion)...)
	entries := in.entries(shipped)
	// Only a table that is there is checked: a forma that writes no folder
	// leaves the one an earlier forma wrote.
	home := in.formaHome(string(data), true)
	if _, listed := folders.Get(string(data), home.kind, home.label); listed {
		entries = append(entries, home)
	}
	for _, e := range entries {
		got, ok := folders.Get(string(data), e.kind, e.label)
		switch {
		case e.wanted && !ok:
			add(`%s has no table %s for %s`, p, e.name(), e.what)
		case e.wanted && got != e.path:
			add(`%s in %s points at %q, not %s`, e.name(), p, got, e.path)
		case !e.wanted && ok:
			add(`%s in %s is for %s, which this release does not have`, e.name(), p, e.what)
		}
	}
	if len(ships) == 0 || !centurion {
		return problems
	}
	l, err := in.workflows(ctx)
	if err != nil {
		add("centurion workflow list failed: %v", err)
		return problems
	}
	ours := map[string]bool{}
	for _, tool := range ships {
		ours[folders.Label(tool)] = true
	}
	ours[home.label] = true
	listed := map[string]bool{}
	report := func(entry, what string, found []string) {
		for _, problem := range found {
			if ours[entry] {
				add("%s: %s", what, problem)
			} else {
				in.say("in a folder lgs did not add, %s: %s", what, problem)
			}
		}
	}
	for _, f := range l.Folders {
		listed[f.Entry] = true
		report(f.Entry, "folder "+f.Entry, f.Problems)
	}
	for _, w := range l.Workflows {
		name := w.Path
		if w.Name != nil {
			name = *w.Name
		}
		report(w.Entry, "workflow "+name, w.Problems)
	}
	for _, tool := range ships {
		if !listed[folders.Label(tool)] {
			add("Centurion does not list the workflows of %s", tool)
		}
	}
	return problems
}

func (in *Installer) workflows(ctx context.Context) (listing, error) {
	var l listing
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, in.path("bin", "centurion"), "workflow", "list", "--json")
	cmd.WaitDelay = time.Second
	cmd.Env = in.centurionEnv()
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return l, fmt.Errorf("%w %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return l, err
	}
	if json.Unmarshal(out, &l) != nil || l.Format != "centurion.workflows.v1" {
		return l, errors.New("unrecognized answer")
	}
	return l, nil
}
