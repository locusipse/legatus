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

// A change is what listFolders did to the table of one label.
type change struct {
	label    string
	was, now table
}

// A table is one of lgs's tables, as folders.Get reads it.
type table struct {
	path   string
	listed bool
}

func tableOf(text, label string) table {
	path, listed := folders.Get(text, label)
	return table{path, listed}
}

// listFolders writes into Centurion's config.toml a table for each tool in
// ships, and removes the tables of the others. It returns how to undo that. A
// table it cannot write is reported by Check; it does not fail the run.
func (in *Installer) listFolders(ships map[string]bool) (undo func() error, err error) {
	undo = func() error { return nil }
	p := in.path("centurion", "config.toml")
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return undo, nil
	} else if err != nil {
		return undo, err
	}
	file, release, err := in.holdConfig(p)
	if err != nil {
		return undo, err
	}
	defer release()
	st, err := os.Stat(file)
	if err != nil {
		return undo, err
	}
	old, err := os.ReadFile(file)
	if err != nil {
		return undo, err
	}
	text := string(old)
	var changes []change
	for _, tool := range folders.Tools {
		label := folders.Label(tool)
		var next string
		if ships[tool] {
			next, err = folders.Set(text, label, folders.Path(in.Home, tool))
		} else {
			next, err = folders.Remove(text, label)
		}
		if err != nil {
			in.say("left %s as it is for the workflows of %s: %v", p, tool, err)
			continue
		}
		if next != text {
			changes = append(changes, change{label, tableOf(text, label), tableOf(next, label)})
		}
		text = next
	}
	if len(changes) == 0 {
		return undo, nil
	}
	if err := atomicfile.Write(file, []byte(text), st.Mode().Perm()); err != nil {
		return undo, err
	}
	return func() error { return in.putBack(p, string(old), text, changes) }, nil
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
		if tableOf(text, c.label) != c.now {
			in.say("left [workflow_folder.%q] in %s as it is: it was changed meanwhile", c.label, p)
			continue
		}
		var next string
		switch {
		case !c.was.listed:
			next, err = folders.Remove(text, c.label)
		case c.was.path != "":
			next, err = folders.Set(text, c.label, c.was.path)
		default:
			errs = append(errs, fmt.Errorf("put %s back in %s: it named no path before; remove the path line by hand", c.label, p))
			continue
		}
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

// verifyFolders returns what is wrong with the folders of workflows: a table
// that is missing or points elsewhere, and a workflow with a problem.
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
	for _, tool := range folders.Tools {
		label := folders.Label(tool)
		got, ok := folders.Get(string(data), label)
		switch {
		case slices.Contains(ships, tool) && !ok:
			add(`%s has no table [workflow_folder."%s"] for the workflows of %s`, p, label, tool)
		case slices.Contains(ships, tool) && got != folders.Path(in.Home, tool):
			add(`[workflow_folder."%s"] in %s points at %q, not %s`, label, p, got, folders.Path(in.Home, tool))
		case !slices.Contains(ships, tool) && ok:
			add(`[workflow_folder."%s"] in %s lists workflows this release does not have`, label, p)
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
