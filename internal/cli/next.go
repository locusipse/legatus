package cli

// What comes after `lgs new`: `lgs build`, or what is open before it.

import (
	"context"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/tool"
)

// exited is the exit code of a forma that has said what there was to say.
type exited int

func (e exited) Error() string { return "forma failed" }

// next says what follows for the project of this folder. What cannot be read is
// not said: forma has said its own.
func (a *app) next(ctx context.Context) {
	t, err := buildTools()
	if err != nil {
		return
	}
	p, err := t.Find(ctx, "")
	if err != nil {
		return
	}
	const command = "'lgs build'"
	g, err := t.Green(ctx, p.Folder, "")
	switch {
	case err != nil:
	case !g.Green:
		// forma has just said what is open.
		a.say("before %s: close what 'lgs forma green %s' lists", command, build.Word(p.Folder))
	default:
		answer, err := t.Units(ctx, p.ID, "", nil)
		switch {
		case err != nil || answer.Refused != "":
		case len(answer.Units) == 0:
			a.say("before %s: %s", command, build.NoParts(p.Name, p.Folder))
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

// helps reports whether args ask a command for its usage.
func helps(args []string) bool {
	return slices.ContainsFunc(args, func(x string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(x, "-"), "=")
		return strings.HasPrefix(x, "-") && (name == "h" || name == "help")
	})
}

// formaThen runs forma in this terminal and, when it ended well, says what
// follows. It returns forma's failure as its exit code.
func (a *app) formaThen(ctx context.Context, forma string, argv []string, after func()) error {
	run, release := a.interrupts(forma)
	defer release()
	code, err := run(argv)
	if err != nil {
		return err
	}
	after()
	if code != 0 {
		return exited(code)
	}
	a.next(ctx)
	return nil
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
		_, err = tool.Run(ctx, nil, "git", "-C", folder, "commit", "--quiet", "--allow-empty", "--only", "-m", "Start the project")
	}
	if err != nil {
		a.say("the new repository has no commit, and a build starts from one (%v). Make one with\n  git -C %s commit --allow-empty --only -m \"Start the project\"",
			err, build.Word(folder))
		return
	}
	a.say("made the first commit of the new repository, with nothing in it and your git identity: a build starts from a commit")
}
