//go:build darwin || linux

package cli

// A project's commands are steps of the run, with the built programs.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/profile"
)

// scripted makes the project desk of one unit, model, whose eval runs
// ./scripts/check of the repository, which holds script.
func (w *world) scripted(script string, seconds int, heavy bool) (folder, repo string) {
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
		Commands: []profile.Command{{Argv: []string{"./scripts/check"}, Heavy: heavy, TimeoutSeconds: seconds}}}); err != nil {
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
	_, repo := w.scripted("echo not yet\nexit 1\n", 60, false)
	term := w.begin(repo)
	says(t, term, "asks to be allowed", ":./scripts/check",
		"the evals of \"desk\" run commands on this machine", "To take one back: 'lgs centurion grant list'")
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
	_, repo := w.scripted("echo the-reason\ni=0; while [ $i -lt 2000 ]; do echo line-$i >&2; i=$((i+1)); done\necho the-end >&2\nexit 3\n", 60, false)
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
	for _, want := range []string{"exit status 3", "the-reason", "line-1999", "only its end is kept"} {
		if !strings.Contains(turns[told], want) {
			t.Errorf("no %q in\n%s", want, turns[told])
		}
	}
	if strings.Contains(turns[told], "line-1\\n") {
		t.Error("the builder was told the beginning")
	}
}

// With more said of the failed evals than a turn is given, each is still named
// with the end of its reason.
func TestEveryFailedEvalIsNamedToTheBuilder(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.scripted("i=0; while [ $i -lt 400 ]; do echo noise-$i; echo noise-$i >&2; i=$((i+1)); done\n"+
		"echo reason-$1\nexit 1\n", 60, false)
	w.node(folder, partID(0), "library", "model", deskSystem, map[string]any{"intent": "It is model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`./scripts/check one` succeeds", "`./scripts/check two` succeeds", "`./scripts/check three` succeeds"}})
	w.commitDesign(folder)
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	if code := term.Exit(); code != ExitFailed {
		t.Fatal(code, term.Text())
	}
	turns := w.given("build")
	told := slices.IndexFunc(turns, func(s string) bool { return strings.Contains(s, `"failures"`) })
	if told < 0 {
		t.Fatal("no failures in", len(turns), "turns of the builder")
	}
	for _, want := range []string{"reason-one", "reason-two", "reason-three"} {
		if !strings.Contains(turns[told], want) {
			t.Errorf("no %q in\n%s", want, turns[told])
		}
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
		"test -f shelf.model.txt\n", 60, false)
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

// A heavy command whose daemon dies is run again only when the first one has
// ended: the daemon gave up the slot, so nothing else keeps them apart. The
// first goes on for longer than one step waits for its copy.
func TestALostHeavyCommandIsNotRunBesideTheFirst(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	mark := func(name string) string { return "'" + filepath.Join(w.root, name) + "'" }
	_, repo := w.scripted("echo in >>"+mark("log")+"\n"+
		"if mkdir "+mark("first")+" 2>/dev/null; then echo x >"+mark("held")+"; sleep 150; fi\n"+
		"echo out >>"+mark("log")+"\ntest -f shelf.model.txt\n", 600, true)
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	w.held()
	w.killDaemon()
	w.waitLong(term, "Built: shelf.model")
	allowedThen(t, term, "Built: shelf.model")
	if data, err := os.ReadFile(filepath.Join(w.root, "log")); err != nil || string(data) != "in\nout\nin\nout\n" {
		t.Errorf("run side by side: %q %v", data, err)
	}
}

// What a lost heavy command leaves behind, as a server it started, is waited
// for as long as the command may take. The work then goes on beside it: what
// was built and paid for is not thrown away.
func TestWhatALostHeavyCommandLeftBehindDoesNotEndTheBuild(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	mark := func(name string) string { return "'" + filepath.Join(w.root, name) + "'" }
	_, repo := w.scripted("if mkdir "+mark("first")+" 2>/dev/null; then\n"+
		"  sleep 600 >/dev/null 2>&1 &\n  echo $! >"+mark("server")+"; echo x >"+mark("held")+"; sleep 10\nfi\n"+
		"test -f shelf.model.txt\n", 60, true)
	// The server is this test's own, and ends with it.
	t.Cleanup(func() {
		data, err := os.ReadFile(filepath.Join(w.root, "server"))
		if pid, bad := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && bad == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	w.wrapHost()
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	w.held()
	w.killDaemon()
	w.waitLong(term, "Built: shelf.model")
	allowedThen(t, term, "Built: shelf.model")
	says(t, term, "may still run")
	if n := len(w.given("build")); n != 1 {
		t.Error(n, "turns of the builder")
	}
}

// A change of the design that needs a program nobody allowed ends the build,
// and the next one asks once and builds what is missing.
func TestAChangeThatNeedsANewProgramIsAskedAboutByTheNextBuild(t *testing.T) {
	w := newInstall(t, fakehost.Replies{Reviews: reviews(found(silent("The model is silent", "shelf.model")), found()),
		Answers: []fakehost.CatchUp{{Why: "It was answered.", Edits: []fakehost.Edit{{Node: "shelf.model",
			Manifest: map[string]any{"invariants": []string{"`grep -q . shelf.model.txt` succeeds"}}}}}}})
	folder, repo := w.shelf(part{name: "model"}, part{name: "clock"})
	w.wrapHost()
	w.build(t, repo, "Waiting for you: 1 decision in Forma")
	w.answers(folder, w.open(folder, "question"), sayIt)
	term := w.begin(repo)
	approve(term)
	term.Wait("a command needs")
	term.Exit()
	says(t, term, "grep", "the next lgs build asks you to approve it")

	term = w.begin(repo)
	says(t, term, "asks to be allowed", "/grep")
	approve(term)
	term.Wait("Approve to start")
	says(t, term, "Build 1 unit of desk")
	approve(term)
	allowedThen(t, term, "Built: shelf.model")
}

// The same script of another project is another one to allow.
func TestAnotherProjectsScriptIsAskedAbout(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.scripted("test -f shelf.model.txt\n", 60, false)
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	allowedThen(t, term, "Built: shelf.model")

	folder, other := w.system("case", map[string]string{"lid": "./scripts/check"})
	if err := os.MkdirAll(filepath.Join(other, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "scripts", "check"), []byte("#!/bin/sh\ntest -f shelf.lid.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(other, "git", "add", "--all")
	w.run(other, "git", "commit", "-q", "-m", "the check")
	w.keep(folder, other, "case", false, "./scripts/check")
	term = w.begin(other)
	says(t, term, "asks to be allowed", "/case:./scripts/check")
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	allowedThen(t, term, "Built: shelf.lid")
	if n := strings.Count(w.grantList(), ":./scripts/check"); n < 2 {
		t.Error("entries of a script:", n)
	}
}

// Units of two repositories run their commands at once, each in a copy of its
// own: each command waits for the other's.
func TestTwoRepositoriesRunTheirCommandsAtOnce(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	command := func(name, other string) string { return "sh " + w.root + "/meet.sh " + name + " " + other }
	w.write("meet.sh", "pwd >'"+w.root+"'/in.$1\ni=0; while [ ! -e '"+w.root+"'/in.$2 ] && [ $i -lt 1200 ]; do sleep 0.1; i=$((i+1)); done\n"+
		"test -e '"+w.root+"'/in.$2 && test -f shelf.$1.txt\n")
	repo, two := w.apart(part{name: "model", command: command("model", "search")}, part{name: "search", command: command("search", "model")})
	term := w.begin(repo)
	approve(term)
	finished(t, term, "Built: ")
	if a, b := w.commits(repo), w.commits(two); a != "shelf.model" || b != "shelf.search" {
		t.Fatal(a, "|", b, "\n", term.Text())
	}
	first, err := os.ReadFile(filepath.Join(w.root, "in.model"))
	if err != nil {
		t.Fatal(err)
	}
	if second, err := os.ReadFile(filepath.Join(w.root, "in.search")); err != nil || string(first) == string(second) {
		t.Fatal(string(first), string(second), err)
	}
	w.noWorktrees(repo)
	w.noWorktrees(two)
}

// An update carries a yes to the build's programs over to the new build.
func TestAnUpdateCarriesTheYesToABuildsPrograms(t *testing.T) {
	tree := t.TempDir()
	archive := filepath.Join(tree, "tree.tar")
	if out, err := exec.Command("git", "-C", "../..", "archive", "-o", archive, "HEAD").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if out, err := exec.Command("tar", "-xf", archive, "-C", tree).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	// The next release's build is another one, and needs no more.
	for file, change := range map[string][2]string{
		"bundle.json": {`"version": 13`, `"version": 14`},
		"main.lua":    {"local LOST_TRIES", "-- The next release.\nlocal LOST_TRIES"},
	} {
		path := filepath.Join(tree, "workflows", "build", file)
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), change[0]) {
			t.Fatal(path, err)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), change[0], change[1], 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.scripted("test -f shelf.model.txt\n", 60, false)
	term := w.begin(repo)
	approve(term)
	term.Wait("Approve to start")
	approve(term)
	allowedThen(t, term, "Built: shelf.model")

	w.update(tree)

	w.edited(folder, partID(0), map[string]any{"intent": "It is another model."})
	term = w.begin(repo)
	if said := flat(term.Text()); strings.Contains(said, "asks to be allowed") || !strings.Contains(said, "Approve to start") {
		t.Fatal("asked again:\n" + term.Text())
	}
	term.Send("q")
	term.Exit()
}

// A copy that cannot be made is asked for again; when none can be, the message
// names the git tree that holds what the builder wrote.
func TestWhatWasWrittenIsNamedWhenNoCopyCanBeMade(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	w.wrapHost()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// Only a copy for an eval fails: its folder is the one named check-.
	w.write("cut/git", "#!/bin/sh\ncase \"$*\" in *'worktree add'*/check-*) echo x >>'"+w.root+"/asked'; echo 'fatal: no room' >&2; exit 128;; esac\nexec "+real+" \"$@\"\n")
	if err := os.Chmod(filepath.Join(w.root, "cut/git"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := ""
	for _, e := range w.env {
		if v, ok := strings.CutPrefix(e, "PATH="); ok {
			path = v
		}
	}
	w.setenv("PATH", filepath.Join(w.root, "cut")+string(os.PathListSeparator)+path)
	term := w.begin(repo)
	approve(term)
	if code := term.Exit(); code != ExitFailed {
		t.Error("exit", code)
	}
	said := flat(term.Text())
	tree := regexp.MustCompile(`in git tree ([0-9a-f]{40})`).FindStringSubmatch(said)
	if tree == nil {
		t.Fatal(term.Text())
	}
	if got := w.run(repo, "git", "show", tree[1]+":shelf.model.txt"); got != "shelf.model\n" {
		t.Errorf("%q", got)
	}
	if asked, err := os.ReadFile(filepath.Join(w.root, "asked")); err != nil || strings.Count(string(asked), "x") != 5 {
		t.Error("asked", strings.Count(string(asked), "x"), err)
	}
	if n := len(w.given("build")); n != 1 {
		t.Error(n, "turns of the builder")
	}
}

// A script of the repository is named to the run by its whole entry, so one
// called lgs stands beside the run's own, which the steps start by that word.
func TestAScriptCalledLgsBuilds(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model", command: "./build/lgs"})
	if err := os.MkdirAll(filepath.Join(repo, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "build", "lgs"), []byte("#!/bin/sh\ntest -f shelf.model.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.run(repo, "git", "add", "build/lgs")
	w.run(repo, "git", "commit", "-qm", "the script")
	w.wrapHost()
	term := w.begin(repo)
	approve(term) // to allow the script
	term.Wait("Approve to start")
	approve(term)
	allowedThen(t, term, "Built: shelf.model")
}
