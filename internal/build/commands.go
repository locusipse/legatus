package build

// The commands of an eval as steps of the run: build-copy makes a working
// copy, the workflow runs each command in it, build-remove removes it and
// build-results says what the commands did.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ProgramName is what a run is granted for the first word of a command, and
// runs it by: the word itself, and for a script of the repository its path in
// the working copy, under a label of the project and the repository.
func ProgramName(project, repository, word string) (string, error) {
	if !strings.Contains(word, "/") || filepath.IsAbs(word) {
		return word, nil
	}
	if path := filepath.Clean(word); filepath.IsLocal(path) && path != "." && !slices.Contains(strings.Split(word, "/"), "..") {
		return project + "/" + repository + ":./" + path, nil
	}
	return "", fmt.Errorf("the command %s names no file inside the repository %s", word, repository)
}

// copyWait is how long a working copy that a command still works in is waited
// for, before it is left.
var copyWait = time.Minute

// free takes a working copy for its removal: Centurion and a command it runs
// each hold a shared lock on the folder it runs in. It is false when one still
// does after copyWait.
func (x *step) free(dir string) (func(), bool) {
	f, err := os.Open(dir)
	if err != nil {
		return func() {}, errors.Is(err, fs.ErrNotExist)
	}
	for end := time.Now().Add(copyWait); ; time.Sleep(50 * time.Millisecond) {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return func() { f.Close() }, true
		}
		if time.Now().After(end) || x.ctx.Err() != nil {
			f.Close()
			return nil, false
		}
	}
}

// A copied is a command of an eval, as the workflow runs it in the copy.
type copied struct {
	Argv       []string `json:"argv"`
	Program    string   `json:"program"` // what the run calls its first word by
	DeadlineMS int64    `json:"deadline_ms"`
	Heavy      bool     `json:"heavy"`
}

// mostCommandTime is the longest a workflow may give a command.
const mostCommandTime = 4 * time.Hour

// copyOf makes a working copy for one eval of u: of the commit given, or else
// of the work as it would be committed, which checked names as a tree.
func (x *step) copyOf(u *Unit, repo Repo) (any, error) {
	i := slices.IndexFunc(u.Evals, func(e Eval) bool { return e.ID == x.in.Eval && e.Method == ByCommand })
	if i < 0 {
		return nil, fmt.Errorf("%s has no eval %q that names a command", u.Unit, x.in.Eval)
	}
	commit, checked := x.in.Commit, ""
	var err error
	if commit == "" {
		tip, err := x.tip(u.Repository)
		if err != nil {
			return nil, err
		}
		if checked, err = repo.Merge(x.in.Base, tip, x.in.Tree); err != nil {
			return x.conflict(err)
		}
		if commit, err = repo.CommitTree(checked, tip, "check"); err != nil {
			return nil, err
		}
	} else if checked, err = repo.Tree(commit); err != nil {
		return nil, err
	}
	all, err := x.profiles()
	if err != nil {
		return nil, err
	}
	limit, err := x.limits(u.Repository)
	if err != nil {
		return nil, err
	}
	var commands []copied
	for _, argv := range u.Evals[i].Commands {
		program, err := ProgramName(x.u.Project.ID, u.Repository, argv[0])
		if err != nil {
			return stepRefusal{"work", err.Error()}, nil
		}
		// A bare name is called by the file PATH finds: the run may be granted
		// another of that name.
		if !strings.Contains(program, "/") {
			if found := foundOn(x.in.Path, program); found != "" {
				program = found
			}
		}
		commands = append(commands, copied{argv, program, min(limit(argv), mostCommandTime).Milliseconds(),
			profileHeavy(all[u.Repository], argv)})
	}
	unlock, err := x.running(x.ctx, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer unlock()
	temp, err := x.checkFolder()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(temp, "tree")
	if err := repo.AddWorktree(dir, commit); err != nil {
		os.RemoveAll(temp)
		return nil, err
	}
	home, err := filepath.EvalSymlinks(x.t.Home)
	if err != nil {
		return nil, err
	}
	cwd, err := filepath.Rel(filepath.Join(home, filepath.Dir(buildsDir)), dir)
	if err != nil {
		return nil, err
	}
	return map[string]any{"dir": dir, "cwd": cwd, "commit": commit, "checked": checked, "commands": commands}, nil
}

// checkFolder is a new folder of the build for one working copy of a check.
func (x *step) checkFolder() (string, error) {
	folder, err := x.folder()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(folder, "check-*")
}

// remove removes a working copy that build-copy made, and nothing else.
func (x *step) remove() (any, error) {
	folder, err := x.folder()
	if err != nil {
		return nil, err
	}
	temp := filepath.Dir(x.in.Dir)
	if filepath.Clean(x.in.Dir) != x.in.Dir || filepath.Base(x.in.Dir) != "tree" || filepath.Dir(temp) != folder ||
		!strings.HasPrefix(filepath.Base(temp), "check-") {
		return stepRefusal{"worktree", x.in.Dir + " is no working copy of this build"}, nil
	}
	if realFolder(temp) && realFolder(x.in.Dir) {
		release, ok := x.free(x.in.Dir)
		if !ok {
			return map[string]any{"left": x.in.Dir}, nil
		}
		defer release()
		if repo, ok := linkedCopy(x.in.Dir); ok {
			// The unit's work is paid for: a copy that stays is no failure of it.
			if err := repo.RemoveWorktree(x.in.Dir); err != nil {
				return map[string]any{"stuck": x.in.Dir, "why": err.Error()}, nil
			}
		}
	}
	if err := removeAll(temp); err != nil {
		return map[string]any{"stuck": temp, "why": err.Error()}, nil
	}
	return map[string]any{}, nil
}

// A ranCommand is what the workflow saw of one command.
type ranCommand struct {
	Argv       []string `json:"argv"`
	Passed     bool     `json:"passed"`
	ExitStatus int      `json:"exit_status"`
	Signal     int      `json:"signal"` // that ended it, in place of a status
	TimedOut   bool     `json:"timed_out"`
	DeadlineMS int64    `json:"deadline_ms"`
	Output     string   `json:"output"` // its end, of one that did not pass
	Error      string   `json:"error"`  // why it was not run
}

// ranEval is the commands of one eval that were run, up to the first that did
// not pass.
type ranEval struct {
	ID       string       `json:"id"`
	Commands []ranCommand `json:"commands"`
	// Of record: the entry build-results made, and the commit it is of.
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
	At     string `json:"at,omitempty"`
}

func results(ran []ranEval) []Outcome {
	out := []Outcome{}
	for _, e := range ran {
		o := Outcome{ID: e.ID, Status: StatusPass}
		var said []string
		for _, c := range e.Commands {
			why := ""
			switch {
			case c.Error != "":
				why = "could not be run: " + c.Error
			case c.TimedOut:
				why = fmt.Sprintf("did not end in %s", time.Duration(c.DeadlineMS)*time.Millisecond)
			case !c.Passed && c.Signal != 0:
				why = fmt.Sprintf("was ended by signal %d", c.Signal)
			case !c.Passed:
				why = fmt.Sprintf("failed: exit status %d", c.ExitStatus)
			}
			said = append(said, commandSaid(c.Argv, why, c.Output))
			if why != "" {
				o.Status = StatusFail
			}
		}
		o.Detail = strings.Join(said, "\n")
		out = append(out, o)
	}
	return out
}

// commandSaid is the line of an eval's detail on one command: why is "" for
// one that passed.
func commandSaid(argv []string, why, output string) string {
	line := "`" + strings.Join(argv, " ") + "` succeeded"
	if why != "" {
		line = "`" + strings.Join(argv, " ") + "` " + why + "\n" + output
	}
	return strings.TrimSpace(line)
}

// A toRun is the evals whose commands run again on the tip of a repository
// before its results are recorded.
type toRun struct {
	Repository string    `json:"repository"`
	Commit     string    `json:"commit"`
	Evals      []evalRef `json:"evals"`
}

type evalRef struct {
	Unit string `json:"unit"`
	Eval string `json:"eval"`
}

// reruns is what build-record was given of the commands the workflow ran.
func reruns(ran []ranEval) (map[string]rerun, error) {
	out := map[string]rerun{}
	for _, e := range ran {
		if e.At == "" || e.Status == "" {
			return nil, errors.New("a result of a command names no commit or status")
		}
		out[e.ID] = rerun{e.At, Outcome{ID: e.ID, Status: e.Status, Detail: e.Detail}}
	}
	return out, nil
}
