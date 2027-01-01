package build

// What a build takes from the profile of its repositories: how long a command
// of an eval may take. `lgs build` finds the profiles before it starts the run
// and puts them in the run's input, from which each step is given them: the run
// keeps what was approved when it began, whatever another lgs does meanwhile.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/profile"
	"github.com/locusipse/legatus/internal/tool"
)

// Commands are those the evals name, by the repository of their unit: of every
// unit, or with running those of the units a build of the selection may run,
// which are the selected ones and every one that is built.
func (a Answer) Commands(running bool) map[string][][]string {
	out := map[string][][]string{}
	for _, u := range a.Units {
		if running && !u.Built.Holds() && !slices.Contains(a.Selected, u.Unit) {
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

// profiles are those the run was started with, by repository.
func (x *step) profiles() (map[string]profile.Entry, error) {
	out := map[string]profile.Entry{}
	if x.in.Profiles == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(x.in.Profiles), &out); err != nil {
		return nil, fmt.Errorf("the profiles of the run cannot be read: %w", err)
	}
	return out, nil
}

// errNeedsSlot ends a step that holds no slot of the pool of heavy work before
// it runs a command the profile marks heavy: the workflow asks for the step
// again, holding one. So only the steps that run such a command wait, and the
// steps that decide it are those that know what they are about to run.
var errNeedsSlot = errors.New("the step needs a slot for a heavy command")

func profileHeavy(e profile.Entry, argv []string) bool { return profile.Heavy(e.Commands, argv) }

// slot refuses to run evals of a repository with a heavy command among them in
// a step that holds no slot.
func (x *step) slot(repository string, evals []Eval) error {
	if x.in.Held {
		return nil
	}
	all, err := x.profiles()
	if err != nil {
		return err
	}
	for _, e := range evals {
		for _, argv := range e.Commands {
			if profile.Heavy(all[repository].Commands, argv) {
				return errNeedsSlot
			}
		}
	}
	return nil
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

// stale says why the plan cannot run by the profiles the run was started with:
// a file one was drawn from has another hash at what would be built, as after a
// commit made while a question waited. "" when none has.
func (x *step) stale() (string, error) {
	all, err := x.profiles()
	if err != nil {
		return "", err
	}
	bases := x.bases()
	for _, name := range slices.Sorted(maps.Keys(all)) {
		repo, refused := x.repo(name)
		if refused != nil || bases[name] == "" {
			continue
		}
		changed, err := profile.Changed(x.ctx, repo.Dir, bases[name], all[name].Files)
		if err != nil {
			return "", err
		}
		if len(changed) > 0 {
			return fmt.Sprintf("the profile of %s went out of date: %s is not what it was drawn from. Run lgs build again to have it drafted; "+
				"nothing was built", name, tool.Line(strings.Join(changed, ", "), maxText)), nil
		}
	}
	return "", nil
}

// unprofiled says which repositories a build would run commands of with no
// profile, as after a change of the design that gave one its first command: no
// build runs a command without one. "" when there is none.
func (x *step) unprofiled() (string, error) {
	all, err := x.profiles()
	if err != nil {
		return "", err
	}
	bases := x.bases()
	var none []string
	for _, name := range slices.Sorted(maps.Keys(x.u.Commands(true))) {
		// One that cannot be built from runs nothing.
		if _, refused := x.repo(name); refused != nil || bases[name] == "" {
			continue
		}
		if _, ok := all[name]; !ok {
			none = append(none, name)
		}
	}
	if len(none) == 0 {
		return x.unapproved(), nil
	}
	return fmt.Sprintf("there is no profile of %s yet, and a build runs no command without one: the next lgs build drafts it",
		strings.Join(none, ", ")), nil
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

// RunsLgs reports whether a command's first word may not be granted to a run,
// because it comes to lgs. That is the run's own, one of own, which it starts
// without being asked: by the word lgs, a path or a link. And it is any program
// called lgs: Centurion takes a bare word for the granted program of that file
// name, and a second would leave the word the steps are started by naming two.
// A script of a repository is named by its whole entry, so it is neither.
func RunsLgs(word, path string, own ...string) bool {
	if word == "lgs" {
		return true
	}
	if !strings.Contains(word, "/") {
		word = foundOn(path, word)
	}
	if !filepath.IsAbs(word) {
		return false
	}
	if filepath.Base(word) == "lgs" {
		return true
	}
	found, err := os.Stat(word)
	return err == nil && slices.ContainsFunc(own, func(own string) bool {
		st, err := os.Stat(own)
		return err == nil && os.SameFile(found, st)
	})
}

// OwnLgs says why such a command is refused, and what to name instead.
func OwnLgs(word string) string {
	return fmt.Sprintf("a command of an eval may not run a program called lgs, as %s does: every run has its own lgs, which it "+
		"may start without asking and which can run any command, and another of that name cannot be told from it. Name the "+
		"program that is to run; a build of lgs the project makes, name by its path in the repository, as ./build/lgs, which "+
		"you are then asked to allow", tool.Line(word, maxText))
}

// unapproved says which programs the commands name that the run was not
// started with, as after a change of the design: what a run may run is fixed
// when it starts. "" when there is none, and for a run that runs no command
// itself.
func (x *step) unapproved() string {
	if x.in.Programs == nil {
		return ""
	}
	var missing []string
	for repository, commands := range x.u.Commands(true) {
		for _, argv := range commands {
			name, err := ProgramName(x.u.Project.ID, repository, argv[0])
			if err != nil {
				name = argv[0]
			}
			if RunsLgs(argv[0], x.in.Path, x.t.Self, filepath.Join(x.t.Home, "bin", "lgs")) {
				return OwnLgs(argv[0]) + ". The next lgs build goes on after that"
			}
			// A bare name is the program PATH finds, and no other of that name.
			as := name
			if !strings.Contains(name, "/") {
				as = foundOn(x.in.Path, name)
			}
			if !slices.Contains(x.in.Programs, as) && !slices.Contains(missing, name) {
				missing = append(missing, name)
			}
		}
	}
	if len(missing) == 0 {
		return ""
	}
	slices.Sort(missing)
	return fmt.Sprintf("a command needs %s, which this build was not started with: the next lgs build asks you to approve it "+
		"and goes on", tool.Line(strings.Join(missing, ", "), maxText))
}

// foundOn is the program named name in the first folder of path that holds one,
// as exec.LookPath finds it there, or "".
func foundOn(path, name string) string {
	for _, dir := range filepath.SplitList(path) {
		found := filepath.Join(dir, name)
		if st, err := os.Stat(found); filepath.IsAbs(dir) && err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return found
		}
	}
	return ""
}
