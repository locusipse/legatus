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

// listFolders writes into Centurion's config.toml a table for each tool in
// ships, and removes the tables of the others. It returns how to put the file
// back. A table it cannot write is reported by Check; it does not fail the
// run.
func (in *Installer) listFolders(ships map[string]bool) (undo func() error, err error) {
	undo = func() error { return nil }
	p := in.path("centurion", "config.toml")
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return undo, nil
	}
	if err != nil {
		return undo, err
	}
	old, err := os.ReadFile(p)
	if err != nil {
		return undo, err
	}
	text := string(old)
	for _, tool := range folders.Tools {
		var next string
		if ships[tool] {
			next, err = folders.Set(text, folders.Label(tool), folders.Path(in.Home, tool))
		} else {
			next, err = folders.Remove(text, folders.Label(tool))
		}
		if err != nil {
			in.say("left %s as it is for the workflows of %s: %v", p, tool, err)
			continue
		}
		text = next
	}
	if text == string(old) {
		return undo, nil
	}
	// A link to the file stays a link.
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return undo, err
	}
	perm := st.Mode().Perm()
	if err := atomicfile.Write(target, []byte(text), perm); err != nil {
		return undo, err
	}
	return func() error { return atomicfile.Write(target, old, perm) }, nil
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
				in.say("in a folder lgts did not add, %s: %s", what, problem)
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
