package build

// What a build takes from the profile of its repositories: how long a command
// of an eval may take, and which are heavy. `lgs build` finds the profile
// before it starts the run and pins it for the run's steps, so that the run
// keeps what was approved when it began.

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
	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/tool"
)

// Commands are those the evals name, by the repository of their unit: of every
// unit, or with running those of the units a build of the selection may run,
// which are the selected ones and every one that is built.
func (a Answer) Commands(running bool) map[string][][]string {
	out := map[string][][]string{}
	for _, u := range a.Units {
		if running && !u.Built.holds() && !slices.Contains(a.Selected, u.Unit) {
			continue
		}
		for _, e := range slices.Concat(u.Evals, u.Shared) {
			if e.Method != ByCommand {
				continue
			}
			for _, argv := range e.Commands {
				if !slices.ContainsFunc(out[u.Repository], func(o []string) bool { return slices.Equal(o, argv) }) {
					out[u.Repository] = append(out[u.Repository], argv)
				}
			}
		}
	}
	return out
}

func (t Tools) pinned(project string) string {
	return filepath.Join(t.Home, buildsDir, project+".profile.json")
}

// Pin keeps the profiles a project's next build runs with, by repository.
func (t Tools) Pin(project string, entries map[string]profile.Entry) error {
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(t.Home, buildsDir), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(t.pinned(project), data, 0o600)
}

// profiles are those pinned for the run, none when nothing was.
func (x *step) profiles() (map[string]profile.Entry, error) {
	out := map[string]profile.Entry{}
	data, err := os.ReadFile(x.t.pinned(x.u.Project.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(data, &out)
}

// limits is how long each command of a repository may take.
func (x *step) limits(repository string) (func([]string) time.Duration, error) {
	all, err := x.profiles()
	if err != nil {
		return nil, err
	}
	commands := all[repository].Commands
	return func(argv []string) time.Duration { return profile.Limit(commands, argv, commandLimit) }, nil
}

// uses is what a step that runs these evals of a repository takes of
// Centurion's pools. A step answers it, and no workflow sends it yet.
func (x *step) uses(repository string, evals []Eval) (map[string]int, error) {
	all, err := x.profiles()
	if err != nil {
		return nil, err
	}
	var run [][]string
	for _, e := range evals {
		if e.Method == ByCommand {
			run = append(run, e.Commands...)
		}
	}
	return profile.Uses(all[repository].Commands, run), nil
}

// outdated says of each repository whose build changed a file its profile was
// drawn from that it did: the build went on with the profile it began with.
func (x *step) outdated(ctx context.Context) ([]string, error) {
	all, err := x.profiles()
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		repo, refused := x.repo(name)
		if refused != nil {
			continue
		}
		tip, err := x.tip(name)
		if err != nil || tip == "" {
			return out, err
		}
		changed, err := profile.Changed(ctx, repo.Dir, tip, all[name].Files)
		if err != nil {
			return nil, err
		}
		if len(changed) > 0 {
			out = append(out, fmt.Sprintf("%s of %s changed, which its profile was drawn from. The build went on with the profile it began with; "+
				"an lgs build that starts from this code has it assessed again", tool.Line(strings.Join(changed, ", "), maxText), name))
		}
	}
	return out, nil
}
