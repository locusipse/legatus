package cli

// The way from an idea to a build, by what the screens say.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakehost"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/service"
)

// `lgs new` in an empty folder leaves a repository a build can start from, and
// ends with what is open before one.
func TestNewEndsWithWhatIsOpen(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	dir := filepath.Join(w.root, "desk")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	term := faketerm.Start(t, w.cmd(dir, w.lgs, "new", "--", "- a lending desk"))
	term.Wait("q leave")
	term.Send("q")
	term.Wait("before 'lgs build': the design of \"desk\" has no part to build yet")
	term.Exit()
	says(t, term, "made the first commit of the new repository")
	if log := w.run(dir, "git", "log", "--format=%s"); log != "Start the project\n" {
		t.Errorf("%q", log)
	}
}

// `lgs forma queue` is Forma's command: `lgs` adds no line of its own to it.
func TestTheQueueIsHandedOverAsItIs(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	_, repo := w.shelf(part{name: "model"})
	out, err := w.lgsIn(repo, "forma", "queue", "--project", "desk").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if strings.Contains(string(out), "lgs: ") {
		t.Errorf("lgs added to what forma said:\n%s", out)
	}
}

// A person who stops Centurion under an open build stops it: the screen starts
// none and says how to go on or end. After a crash it goes on by itself.
func TestAStoppedBuildIsNotTakenUpAgain(t *testing.T) {
	for _, how := range []string{"stopped", "killed"} {
		t.Run(how, func(t *testing.T) {
			w := newInstall(t, fakehost.Replies{})
			at := func(name string) string { return filepath.Join(w.root, name) }
			w.write("slow.sh", "echo x >>'"+at("ran")+"'; while [ -e '"+at("hold")+"' ]; do sleep 0.2; done; test -f shelf.model.txt\n")
			w.write("hold", "")
			folder, repo := w.system("desk", map[string]string{"model": "sh " + at("slow.sh")})
			w.keep(folder, repo, "desk", false, "sh")
			term := w.begin(repo)
			approve(term)
			term.Wait("running: shelf.model: sh")
			ran := func() int {
				data, _ := os.ReadFile(at("ran"))
				return len(data) / 2
			}
			for end := time.Now().Add(time.Minute); ran() == 0; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the command did not start\n" + term.Text())
				}
			}
			served := func() bool {
				held, err := service.Locked(filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db.serve.lock"))
				if err != nil {
					t.Fatal(err)
				}
				return held
			}
			if how == "killed" {
				w.killDaemon()
				for end := time.Now().Add(2 * time.Minute); ran() < 2; time.Sleep(100 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("it did not go on\n" + term.Text())
					}
				}
				os.Remove(at("hold"))
				term.Wait("Built: shelf.model")
				term.Exit()
				return
			}
			w.run(w.root, w.lgs, "centurion", "serve", "stop")
			term.Wait("Centurion was stopped")
			time.Sleep(6 * time.Second)
			if served() || ran() != 1 {
				t.Fatalf("a daemon was started again: %v, %d runs of the command\n%s", served(), ran(), term.Text())
			}
			says(t, term, "To end this: lgs build --stop", "To go on: lgs follow ")
			os.Remove(at("hold"))
			term.Send("q")
			term.Exit()
		})
	}
}

// At a question, what is said of a stop fits the screen, and the answer takes
// the build up.
func TestAStopAtTheQuestionOfABuild(t *testing.T) {
	w := newInstall(t, fakehost.Replies{})
	folder, repo := w.system("desk", map[string]string{"model": "test -f shelf.model.txt"})
	w.keep(folder, repo, "desk", false, "test", "-f", "shelf.model.txt")
	w.allowed("test")
	term := w.begin(repo)
	w.run(w.root, w.lgs, "centurion", "serve", "stop")
	term.Wait("Centurion was stopped; an answer starts it again")
	approve(term)
	finished(t, term, "Built: shelf.model")
}

// The first commit of a new repository holds nothing, also when a file is
// staged by then.
func TestTheFirstCommitTakesNothingStaged(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "t"}, {"config", "user.email", "t@example.invalid"}} {
		git(t, dir, args...)
	}
	if err := os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "mine.txt")
	var said strings.Builder
	(&app{stderr: &said}).firstCommit(t.Context(), dir)
	if got := git(t, dir, "show", "--name-only", "--format=%s", "HEAD"); strings.TrimSpace(got) != "Start the project" {
		t.Errorf("%q %s", got, said.String())
	}
}

// When the first commit fails, the reason is said.
func TestWhyTheFirstCommitFailedIsSaid(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "t"}, {"config", "user.email", "t@example.invalid"}} {
		git(t, dir, args...)
	}
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho the hook says no >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	(&app{stderr: &said}).firstCommit(t.Context(), dir)
	if strings.Contains(said.String(), "<nil>") || !strings.Contains(said.String(), "the hook says no") {
		t.Error(said.String())
	}
	// The command it names makes the commit, once the hook lets it.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	_, command, _ := strings.Cut(said.String(), "Make one with\n")
	if out, err := exec.Command("sh", "-c", strings.TrimSpace(command)).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	git(t, dir, "rev-parse", "HEAD")
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	return string(out)
}
