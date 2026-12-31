//go:build darwin || linux

package cli

// A project's commands are steps of the run, with the built programs.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/profile"
)

// scripted makes the project desk of one unit, model, whose eval runs
// ./scripts/check of the repository, which holds script.
func (w *world) scripted(script string, seconds int) (folder, repo string) {
	w.t.Helper()
	w.asks = true
	folder, repo = w.shelf(part{name: "model", command: "./scripts/check"})
	if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "scripts", "check"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.run(repo, "git", "add", "--all")
	w.run(repo, "git", "commit", "-q", "-m", "the check")
	if err := profile.Keep(folder, profile.Entry{Repository: "desk",
		Branch: strings.TrimSpace(w.run(repo, "git", "symbolic-ref", "--short", "HEAD")), Commit: w.head(repo),
		Commands: []profile.Command{{Argv: []string{"./scripts/check"}, TimeoutSeconds: seconds}}}); err != nil {
		w.t.Fatal(err)
	}
	w.run(folder, "git", "add", "--all")
	w.run(folder, "git", "commit", "-q", "--allow-empty", "-m", "the profile")
	return folder, repo
}

// A script of the repository that the build changes runs in its changed form.
func TestAScriptRunsAsTheBuildLeftIt(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Build: map[string]map[string]string{"shelf.model": {
		"shelf.model.txt": "x\n", "scripts/check": "#!/bin/sh\ntest -f shelf.model.txt\n"}}})
	_, repo := w.scripted("echo not yet\nexit 1\n", 60)
	term := w.begin(repo)
	says(t, term, "asks to be allowed", ":./scripts/check")
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	allowedThen(t, term, "Built: shelf.model")
	if got := w.grantList(); !strings.Contains(got, ":./scripts/check") {
		t.Error("the script is not listed by its project:\n" + got)
	}
	w.noWorktrees(repo)
}

// A command that does not pass gives the builder the end of what it said, and
// a script that is not there fails its eval.
func TestAFailedCommandShowsTheEndOfItsOutput(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.scripted("i=0; while [ $i -lt 2000 ]; do echo line-$i; i=$((i+1)); done\necho the-end >&2\nexit 3\n", 60)
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	if code := term.Exit(); code != ExitFailed || !strings.Contains(flat(term.Text()), "no unit passed") {
		t.Fatal(code, term.Text())
	}
	turns := w.given("build")
	told := slices.IndexFunc(turns, func(s string) bool { return strings.Contains(s, "the-end") })
	if told < 0 {
		t.Fatalf("the builder was not told the end, in %d turns:\n%s", len(turns), strings.Join(turns, "\n"))
	}
	for _, want := range []string{"exit status 3", "line-1999"} {
		if !strings.Contains(turns[told], want) {
			t.Errorf("no %q in\n%s", want, turns[told])
		}
	}
	if strings.Contains(turns[told], "line-1\\n") {
		t.Error("the builder was told the beginning")
	}
}

// Centurion is killed while a command runs. The command is run again in a copy
// of its own, the builder is not asked again, and the first copy stays until
// nothing works there.
func TestCenturionIsKilledDuringACommand(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	mark := func(name string) string { return "'" + filepath.Join(w.root, name) + "'" }
	_, repo := w.scripted("pwd >>"+mark("where")+"\n"+
		"if mkdir "+mark("first")+" 2>/dev/null; then echo x >"+mark("held")+"; sleep 20; ls shelf.model.txt >"+mark("survived")+" 2>&1; fi\n"+
		"test -f shelf.model.txt\n", 60)
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	w.held()
	w.killDaemon()
	w.waitLong(term, "Built: shelf.model")
	allowedThen(t, term, "Built: shelf.model")
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(w.root, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	where := strings.Split(read("where"), "\n")
	if len(where) < 2 || where[0] == where[1] {
		t.Error("run again in", where)
	}
	if got := read("survived"); got != "shelf.model.txt" {
		t.Error("its copy was removed under it:", got)
	}
	if n := len(w.given("build")); n != 1 {
		t.Error(n, "turns of the builder")
	}
	w.noWorktrees(repo)
}

// runsItsCommands is the last commit whose lgs ran a build's commands itself.
const runsItsCommands = "2267f6c"

// A build left at its question before the update goes on after it, with its
// steps running the commands as they did: remove with that way of running them.
func TestABuildLeftByAnEarlierLgsFinishes(t *testing.T) {
	w, update := updatedFrom(t, runsItsCommands, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo)
	term.Send("q")
	term.Exit()

	update()

	term = w.begin(repo)
	says(t, term, "Approve to start")
	approve(term)
	finished(t, term, "Built: shelf.model")
	w.noWorktrees(repo)
}
