package cli

// What comes after a command of forma that made or worked a design: `lgs
// build`, or what is open before it.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/tool"
)

// exited is the exit code of a forma that has said what there was to say.
type exited int

func (e exited) Error() string { return "forma failed" }

// next says what follows for the project ref names, or for that of this folder.
// What cannot be read is not said: forma has said its own.
func (a *app) next(ctx context.Context, ref string) {
	t, err := buildTools()
	if err != nil {
		return
	}
	p, err := t.Find(ctx, ref)
	if err != nil {
		return
	}
	command := "'lgs build'"
	if ref != "" {
		command = "'lgs build --project " + build.Word(ref) + "'"
	}
	g, err := t.Green(ctx, p.Folder, "")
	switch {
	case err != nil:
	case !g.Green:
		a.say("before %s: %s", command, g.NotGreen("", p.Name))
	default:
		answer, err := t.Units(ctx, p.ID, "", nil)
		switch {
		case err != nil || answer.Refused != "":
		case len(answer.Units) == 0:
			a.say("before %s: %s", command, build.NoParts(p.Name))
		case !answer.Committed:
			a.say("before %s: %s", command, build.Uncommitted(p.Folder))
		default:
			for _, r := range answer.Repositories {
				if r.Base == "" && r.Problem == "" {
					a.say("before %s: %s", command, build.NoCommit(r.Name, r.Path))
					return
				}
			}
			a.say("next: %s", command)
		}
	}
}

// helps reports whether args ask a command for its usage, or for something that
// is no work on the design.
func helps(args []string, more ...string) bool {
	return slices.ContainsFunc(args, func(x string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(x, "-"), "=")
		return strings.HasPrefix(x, "-") && (name == "h" || name == "help" || slices.Contains(more, name))
	})
}

// formaThen runs forma in this terminal and, when it ended well, says what
// follows. It returns forma's failure as its exit code.
func (a *app) formaThen(ctx context.Context, forma string, argv []string, ref string, after func()) error {
	run, release := a.interrupts(forma)
	defer release()
	code, err := run(argv)
	if err != nil {
		return err
	}
	if after != nil {
		after()
	}
	if code != 0 {
		return exited(code)
	}
	a.next(ctx, ref)
	return nil
}

// projectOf is the project that args of `forma queue` name, or "".
func projectOf(args []string) string {
	for i, x := range args {
		name, value, given := strings.Cut(strings.TrimLeft(x, "-"), "=")
		switch {
		case !strings.HasPrefix(x, "-") || name != "project":
		case given:
			return value
		case i+1 < len(args):
			return args[i+1]
		}
	}
	return ""
}

// firstCommit commits once, with nothing in it, in a repository that `lgs new`
// made and that has no commit: a build branches from one. The repository is
// forma's making, so no work of the person's is in it, and the identity is
// theirs.
func (a *app) firstCommit(ctx context.Context, folder string) {
	if _, err := tool.GitRead(ctx, folder, nil, "rev-parse", "--git-dir"); err != nil {
		return // none was made
	}
	if _, err := tool.GitRead(ctx, folder, nil, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		return
	}
	err := tool.CanCommit(ctx, folder)
	if err == nil {
		_, err = tool.Run(ctx, nil, "git", "-C", folder, "commit", "--quiet", "--allow-empty", "-m", "Start the project")
	}
	if err != nil {
		a.say("the new repository has no commit, and a build starts from one (%v). Make one with\n  git -C %s commit --allow-empty -m \"Start the project\"",
			errors.Unwrap(err), build.Word(folder))
		return
	}
	a.say("made the first commit of the new repository, with nothing in it and your git identity: a build starts from a commit")
}
