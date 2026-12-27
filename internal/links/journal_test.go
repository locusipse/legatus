//go:build darwin || linux

package links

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
	"syscall"
	"testing"
	"time"
)

// asked is one apply, for a process of its own.
type asked struct {
	Tools  Tools
	Repair *Proposal
	Draft  *Draft
}

const askedEnv = "LGS_TEST_APPLY"

// This is the apply process of the tests below: it does nothing by itself.
func TestApplyProcess(t *testing.T) {
	text := os.Getenv(askedEnv)
	if text == "" {
		t.Skip("the other tests start it")
	}
	var a asked
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		t.Fatal(err)
	}
	var got Applied
	var err error
	if a.Repair != nil {
		got, err = a.Tools.Repair(context.Background(), *a.Repair)
	} else {
		got, err = a.Tools.CatchUp(context.Background(), *a.Draft)
	}
	t.Log(got, err)
}

// process is an apply in a process that leads a group of its own, as a step
// does.
func (s *stand) process(a asked) *exec.Cmd {
	s.t.Helper()
	a.Tools = s.tools
	data, err := json.Marshal(a)
	if err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestApplyProcess$", "-test.v")
	cmd.Env = append(os.Environ(), askedEnv+"="+string(data))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func (s *stand) commits() int { return len(strings.Fields(s.git("app", "rev-list", "HEAD"))) }

// A step killed at any point of an apply leaves nothing half made: the next
// command puts the project back, and the same change asked again makes it.
func TestAKilledApplyIsPutBack(t *testing.T) {
	ctx := context.Background()
	for name, x := range map[string]struct {
		repair  bool
		at      string
		commits int // of the whole change
	}{
		"repair, after forma committed": {true, "kill-add", 3},
		"repair, half accepted":         {true, "kill-record", 3},
		"repair, after the accept":      {true, "kill-accepted", 3},
		"catch-up, after forma moved":   {false, "kill-move", 3},
		"catch-up, half accepted":       {false, "kill-record", 3},
		"catch-up, after the accept":    {false, "kill-accepted", 3},
	} {
		for _, next := range []string{"looked at", "asked again"} {
			t.Run(name+", "+next, func(t *testing.T) {
				s := newStand(t)
				var a asked
				if x.repair {
					p := s.broken()
					a.Repair = &p
				} else {
					d := s.behind("new")
					a.Draft = &d
				}
				before, err := os.ReadFile(filepath.Join(s.root, "links.json"))
				if err != nil {
					t.Fatal(err)
				}
				start, commits := s.git("app", "rev-parse", "HEAD"), s.commits()
				s.write(x.at, "", 0o644)
				var exit *exec.ExitError
				if out, err := s.process(a).CombinedOutput(); !errors.As(err, &exit) || exit.Exited() {
					t.Fatal("not killed", err, string(out))
				}
				s.write("links.json", string(before), 0o644) // as the files say again
				if next == "looked at" {
					note, err := s.tools.Recover(ctx, "PRJ-app")
					if err != nil || !strings.Contains(note, "cut short") || s.git("app", "rev-parse", "HEAD") != start ||
						s.git("app", "status", "--porcelain", "--untracked-files=all") != "" {
						t.Fatal(note, err, s.git("app", "status", "--porcelain"))
					}
					if note, err = s.tools.Recover(ctx, "PRJ-app"); err != nil || note != "" {
						t.Fatal(note, err)
					}
					return
				}
				var got Applied
				if x.repair {
					got, err = s.tools.Repair(ctx, *a.Repair)
				} else {
					got, err = s.tools.CatchUp(ctx, *a.Draft)
				}
				if err != nil || !got.Applied || s.commits() != commits+x.commits {
					t.Fatal(got, err, s.git("app", "log", "--oneline"))
				}
			})
		}
	}
}

// What a person did after an apply was killed is not thrown away.
func TestWhatAPersonDidSinceIsKept(t *testing.T) {
	ctx := context.Background()
	for _, what := range []string{"a commit", "a file"} {
		t.Run(what, func(t *testing.T) {
			s := newStand(t)
			d := s.behind("new")
			start := s.git("app", "rev-parse", "HEAD")
			s.write("kill-move", "", 0o644)
			_ = s.process(asked{Draft: &d}).Run()
			s.write("app/graph/mine", "mine", 0o644)
			if what == "a commit" {
				s.git("app", "add", "graph")
				s.git("app", "commit", "-q", "-m", "mine")
				head := s.git("app", "rev-parse", "HEAD")
				_, err := s.tools.Recover(ctx, "PRJ-app")
				if err == nil || !strings.Contains(err.Error(), "cannot be put back") || s.git("app", "rev-parse", "HEAD") != head {
					t.Fatal(err)
				}
				// And nothing more is applied over it.
				got, err := s.tools.CatchUp(ctx, d)
				if err != nil || got.Applied || !strings.Contains(got.Why, "cannot be put back") {
					t.Fatal(got, err)
				}
				return
			}
			note, err := s.tools.Recover(ctx, "PRJ-app")
			if err != nil || !strings.Contains(note, "stash") || s.git("app", "rev-parse", "HEAD") != start ||
				s.git("app", "show", "stash@{0}:graph/mine") != "mine" {
				t.Fatal(note, err)
			}
		})
	}
}

// A stop sent to the step's group between forma's commit and its return leaves
// nothing of the change.
func TestAStopDuringAnApply(t *testing.T) {
	s := newStand(t)
	d := s.behind("new")
	start := s.git("app", "rev-parse", "HEAD")
	s.write("wait-move", "", 0o644)
	s.stop(asked{Draft: &d})
	if s.git("app", "rev-parse", "HEAD") != start || s.git("app", "status", "--porcelain") != "" {
		t.Fatal(s.git("app", "log", "--oneline"))
	}
}

// A commit that was not noted may be a person's, made by the command that was
// about to run: it is kept under a ref, which the message names.
func TestAnUnnotedCommitIsKept(t *testing.T) {
	ctx := context.Background()
	s := newStand(t)
	d := s.behind("new")
	start := s.git("app", "rev-parse", "HEAD")
	s.write("kill-before-move", "", 0o644)
	_ = s.process(asked{Draft: &d}).Run()
	if s.git("app", "rev-parse", "HEAD") != start {
		t.Fatal("something was written before the kill")
	}
	s.write("app/graph/mine", "mine", 0o644)
	s.git("app", "add", "graph")
	s.git("app", "commit", "-q", "-m", "Move a link record")
	head := s.git("app", "rev-parse", "HEAD")
	note, err := s.tools.Recover(ctx, "PRJ-app")
	ref := "refs/lgs/removed/" + head
	if err != nil || !strings.Contains(note, ref) || s.git("app", "rev-parse", ref) != head || s.git("app", "rev-parse", "HEAD") != start {
		t.Fatal(note, err)
	}
}

// A stop sent while forma accepts leaves nothing of the change, though forma
// has committed it by then.
func TestAStopAroundTheAccept(t *testing.T) {
	for _, repair := range []bool{true, false} {
		for _, at := range []string{"wait-record", "wait-accepted"} {
			name := "catch-up, " + at
			if repair {
				name = "repair, " + at
			}
			t.Run(name, func(t *testing.T) {
				s := newStand(t)
				a := s.apply(repair)
				start := s.git("app", "rev-parse", "HEAD")
				s.write(at, "", 0o644)
				s.stop(a)
				if s.git("app", "rev-parse", "HEAD") != start || s.git("app", "status", "--porcelain", "--untracked-files=all") != "" {
					t.Fatal(s.git("app", "log", "--oneline"))
				}
				if _, err := os.Stat(s.tools.journalFile("PRJ-app")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("the journal is kept:", err)
				}
				// forma cannot read a graph with one.
				nodes, _ := filepath.Glob(filepath.Join(s.root, "app", graph, "*"))
				for _, node := range nodes {
					if held, err := os.ReadDir(node); err == nil && len(held) == 0 {
						t.Error("an empty folder is left:", node)
					}
				}
			})
		}
	}
}

// A commit a person made while forma accepted is not taken for the change's,
// before forma's commit or after it: nothing of the history is taken off.
func TestAPersonsCommitDuringTheAcceptIsRefused(t *testing.T) {
	ctx := context.Background()
	for _, at := range []string{"mine-before", "mine-accepted"} {
		for _, how := range []string{"stopped", "killed", "an older forma, stopped"} {
			t.Run(at+", "+how, func(t *testing.T) {
				s := newStand(t)
				d := s.behind("new")
				s.write(at, "", 0o644)
				if how != "stopped" && how != "killed" {
					s.write("old-forma", "", 0o644)
				}
				if how == "killed" {
					// After the person's commit.
					s.write("kill-shown", "", 0o644)
					_ = s.process(asked{Draft: &d}).Run()
				} else {
					s.write("wait-accepted", "", 0o644)
					s.stop(asked{Draft: &d})
				}
				head := s.git("app", "rev-parse", "HEAD")
				_, err := s.tools.Recover(ctx, "PRJ-app")
				if err == nil || !strings.Contains(err.Error(), "another commit") || s.git("app", "rev-parse", "HEAD") != head ||
					s.git("app", "log", "-1", "--format=%s", "--", "graph/mine") != "mine" {
					t.Fatal(err, s.git("app", "log", "--oneline"))
				}
			})
		}
	}
}

// With a forma that commits nothing on record, a change is one commit less, and
// a stopped or killed one is put back the same.
func TestAnOlderFormaThatCommitsNothing(t *testing.T) {
	ctx := context.Background()
	for _, repair := range []bool{true, false} {
		for _, how := range []string{"applied", "wait-accepted", "kill-accepted"} {
			t.Run(fmt.Sprint(repair, " ", how), func(t *testing.T) {
				s := newStand(t)
				a := s.apply(repair)
				s.write("old-forma", "", 0o644)
				start, commits := s.git("app", "rev-parse", "HEAD"), s.commits()
				switch how {
				case "applied":
					var got Applied
					var err error
					if repair {
						got, err = s.tools.Repair(ctx, *a.Repair)
					} else {
						got, err = s.tools.CatchUp(ctx, *a.Draft)
					}
					if err != nil || !got.Applied || s.commits() != commits+2 {
						t.Fatal(got, err, s.git("app", "log", "--oneline"))
					}
					return
				case "wait-accepted":
					s.write(how, "", 0o644)
					s.stop(a)
				default:
					s.write(how, "", 0o644)
					_ = s.process(a).Run()
					if note, err := s.tools.Recover(ctx, "PRJ-app"); err != nil || !strings.Contains(note, "cut short") {
						t.Fatal(note, err)
					}
				}
				if s.git("app", "rev-parse", "HEAD") != start || s.git("app", "status", "--porcelain", "--untracked-files=all") != "" {
					t.Fatal(s.git("app", "log", "--oneline"))
				}
			})
		}
	}
}

// A journal of an earlier version names no proposal and did not note forma's
// commit of it. The change it was left by is put back, and no other commit is
// taken for it.
func TestAJournalThatNamesNoProposalIsPutBack(t *testing.T) {
	ctx := context.Background()
	// The commits of a change after its first, which the journal noted: forma's
	// of the proposal, then this package's.
	for name, x := range map[string]struct {
		subject string
		file    string
		ours    bool // committed
		noted   bool // of it
		back    bool
	}{
		"stopped":                      {"Accept: lgs-0a1b2c3d4e5f", "LIB-1/text.md", true, true, true},
		"killed before ours":           {"Accept: lgs-0a1b2c3d4e5f", "LIB-1/text.md", false, false, true},
		"killed before ours was noted": {"Accept: lgs-0a1b2c3d4e5f", "LIB-1/text.md", true, false, true},
		"a person's subject":           {"Accept: the new limits", "LIB-1/text.md", true, true, false},
		"a node it does not cover":     {"Accept: lgs-0a1b2c3d4e5f", "LIB-9/node.json", true, true, false},
		"a file beside the graph":      {"Accept: lgs-0a1b2c3d4e5f", "../mine", false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStand(t)
			s.write("app/graph/LIB-9/node.json", "app", 0o644)
			s.git("app", "add", "graph")
			s.git("app", "commit", "-q", "-m", "another node")
			p := Project{ID: "PRJ-app", Name: "app", Folder: filepath.Join(s.root, "app")}
			start := s.git("app", "rev-parse", "HEAD")
			commit := func(file, subject string) string {
				s.write("app/graph/"+file, subject, 0o644)
				s.git("app", "add", "graph/"+file)
				s.git("app", "commit", "-q", "-m", subject)
				return s.git("app", "rev-parse", "HEAD")
			}
			j := journal{Project: p, Branch: branch(ctx, p), Start: start, Asked: "x",
				Commits: []string{commit("log", "Move a link record")},
				Nodes:   []string{"LIB-1"}, Folders: []string{"", "LIB-1", "LIB-9"}}
			commit(x.file, x.subject)
			if x.ours {
				last := commit("DROP-1/text.md", catchUpMessage)
				if x.noted {
					j.Commits = append(j.Commits, last)
				}
			}
			if err := s.tools.save(j); err != nil {
				t.Fatal(err)
			}
			head := s.git("app", "rev-parse", "HEAD")
			note, err := s.tools.Recover(ctx, "PRJ-app")
			if !x.back {
				if err == nil || s.git("app", "rev-parse", "HEAD") != head {
					t.Fatal(note, err, s.git("app", "log", "--oneline"))
				}
				return
			}
			if err != nil || !strings.Contains(note, "cut short") || s.git("app", "rev-parse", "HEAD") != start ||
				s.git("app", "status", "--porcelain", "--untracked-files=all") != "" {
				t.Fatal(note, err, s.git("app", "log", "--oneline"))
			}
		})
	}
}

// apply is a repair or a catch-up, for a process of its own.
func (s *stand) apply(repair bool) asked {
	s.t.Helper()
	if repair {
		p := s.broken()
		return asked{Repair: &p}
	}
	d := s.behind("new")
	return asked{Draft: &d}
}

// What git ignores in graph/ is the person's: an apply does not commit it. A
// file of the change that git ignores is committed all the same.
func TestAnApplyLeavesIgnoredFiles(t *testing.T) {
	ctx := context.Background()
	for name, apply := range map[string]func(*stand) (Applied, error){
		"repair":   func(s *stand) (Applied, error) { return s.tools.Repair(ctx, s.broken()) },
		"catch-up": func(s *stand) (Applied, error) { return s.tools.CatchUp(ctx, s.behind("new")) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStand(t)
			s.write("app/.git/info/exclude", ".DS_Store\n*.secret\n*.diff\n", 0o644)
			s.write("app/graph/.DS_Store", "x", 0o644)
			s.write("app/graph/sub/.my [1].secret", "token", 0o644)
			if got, err := apply(s); err != nil || !got.Applied {
				t.Fatal(got, err)
			}
			tracked := s.git("app", "ls-files")
			if strings.Contains(tracked, "DS_Store") || strings.Contains(tracked, "secret") || !strings.Contains(tracked, "graph/PROP-1/change.diff") {
				t.Fatal(tracked)
			}
			if _, err := os.Stat(filepath.Join(s.root, "app/graph/sub/.my [1].secret")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The files of a change that git ignores are put back with it, after a stop
// and after a kill, and no file of the person's is: what stays in graph/ is
// what was there, so forma can read it.
func TestIgnoredFilesOfAChangeArePutBack(t *testing.T) {
	ctx := context.Background()
	for _, repair := range []bool{true, false} {
		for _, how := range []string{"stopped", "killed"} {
			name := "catch-up, " + how
			if repair {
				name = "repair, " + how
			}
			t.Run(name, func(t *testing.T) {
				s := newStand(t)
				var a asked
				if repair {
					p := s.broken()
					a.Repair = &p
				} else {
					d := s.behind("new")
					a.Draft = &d
				}
				s.write("app/.git/info/exclude", "*.diff\n*.md\n*.secret\n.DS_Store\n", 0o644)
				s.write("app/graph/LIB-1/mine.secret", "token", 0o644)
				before, err := os.ReadFile(filepath.Join(s.root, "links.json"))
				if err != nil {
					t.Fatal(err)
				}
				start, was := s.git("app", "rev-parse", "HEAD"), s.under("app/graph")
				s.write("finder-record", "", 0o644)
				if how == "killed" {
					s.write("kill-record", "", 0o644)
					_ = s.process(a).Run()
					s.write("links.json", string(before), 0o644)
					note, err := s.tools.Recover(ctx, "PRJ-app")
					if err != nil || !strings.Contains(note, "cut short") {
						t.Fatal(note, err)
					}
					// What was not committed is kept, though git ignores it.
					if kept := s.git("app", "stash", "show", "--include-untracked", "--name-only", "stash@{0}"); !strings.Contains(kept, "PROP-1/change.diff") {
						t.Fatal(kept)
					}
				} else {
					s.write("wait-record", "", 0o644)
					s.stop(a)
				}
				// The .DS_Store files that appeared meanwhile are no part of the
				// change; the one in a folder the change added goes with it.
				want := append(slices.Clone(was), ".DS_Store", "LIB-1/.DS_Store")
				slices.Sort(want)
				if got := s.under("app/graph"); !slices.Equal(got, want) || s.git("app", "rev-parse", "HEAD") != start ||
					s.git("app", "status", "--porcelain") != "" {
					t.Fatal(got, s.git("app", "status", "--porcelain"))
				}
			})
		}
	}
}

// An ignored file that appears in graph/ while a change is made is not
// committed with it.
func TestAFileIgnoredMeanwhileIsNotCommitted(t *testing.T) {
	s := newStand(t)
	x := s.behind("new")
	s.write("app/.git/info/exclude", ".DS_Store\n*.diff\n*.md\n", 0o644)
	s.write("finder-record", "", 0o644)
	if got, err := s.tools.CatchUp(context.Background(), x); err != nil || !got.Applied {
		t.Fatal(got, err)
	}
	tracked := s.git("app", "ls-files")
	if strings.Contains(tracked, "DS_Store") {
		t.Fatal(tracked)
	}
	for _, f := range []string{"graph/PROP-1/change.diff", "graph/DROP-1/text.md", "graph/LIB-1/text.md"} {
		if !strings.Contains(tracked, f) {
			t.Fatal(f, "is not committed:", tracked)
		}
	}
}

// What a person does to another node while a change is made stays theirs: it is
// neither committed with the change nor taken away with it.
func TestAnEditMeanwhileIsLeftAlone(t *testing.T) {
	for _, how := range []string{"applied", "stopped"} {
		t.Run(how, func(t *testing.T) {
			s := newStand(t)
			s.write("app/graph/LIB-9/node.json", "app", 0o644)
			s.git("app", "add", "graph")
			s.git("app", "commit", "-q", "-m", "another node")
			d, start := s.behind("new"), s.git("app", "rev-parse", "HEAD")
			s.write("edit-record", "", 0o644)
			if how == "stopped" {
				s.write("wait-record", "", 0o644)
				s.stop(asked{Draft: &d})
				if s.git("app", "rev-parse", "HEAD") != start {
					t.Fatal(s.git("app", "log", "--oneline"))
				}
			} else if got, err := s.tools.CatchUp(context.Background(), d); err != nil || !got.Applied {
				t.Fatal(got, err)
			}
			if got := s.git("app", "status", "--porcelain", "--untracked-files=all"); got != "M graph/LIB-9/node.json" {
				t.Fatal(got)
			}
		})
	}
}

// A killed change is put back though git ignores all of graph/, and what it
// left is stashed once.
func TestAKilledApplyIsPutBackInAnIgnoredGraph(t *testing.T) {
	ctx := context.Background()
	s := newStand(t)
	p := s.broken()
	s.write("app/.git/info/exclude", "graph/\n", 0o644)
	start, was := s.git("app", "rev-parse", "HEAD"), s.under("app/graph")
	s.write("kill-record", "", 0o644)
	_ = s.process(asked{Repair: &p}).Run()
	note, err := s.tools.Recover(ctx, "PRJ-app")
	if err != nil || !strings.Contains(note, "stash") || s.git("app", "rev-parse", "HEAD") != start ||
		!slices.Equal(s.under("app/graph"), was) || s.git("app", "status", "--porcelain") != "" {
		t.Fatal(note, err, s.under("app/graph"))
	}
	if list := s.git("app", "stash", "list"); strings.Count(list, "\n") != 0 {
		t.Fatal(list)
	}
	if kept := s.git("app", "stash", "show", "--name-only", "stash@{0}"); !strings.Contains(kept, "PROP-1/change.diff") {
		t.Fatal(kept)
	}
}

// A file the change would edit, which git ignores and no commit holds, could
// not be put back: the change is refused.
func TestAnIgnoredManifestIsRefused(t *testing.T) {
	s := newStand(t)
	d := s.behind("new")
	s.git("app", "rm", "-q", "--cached", "graph/LIB-1/node.json")
	s.git("app", "commit", "-q", "-m", "drop it")
	s.write("app/.git/info/exclude", "*.json\n", 0o644)
	start := s.git("app", "rev-parse", "HEAD")
	got, err := s.tools.CatchUp(context.Background(), d)
	if err != nil || got.Applied || !strings.Contains(got.Why, "git add --force") || s.git("app", "rev-parse", "HEAD") != start {
		t.Fatal(got, err)
	}
}

// An apply that cannot read the project has written nothing and says so: it is
// not taken for one that was cut short.
func TestAnApplyThatCannotReadWritesNothing(t *testing.T) {
	ctx := context.Background()
	for name, apply := range map[string]func(*stand) func() (Applied, error){
		"repair": func(s *stand) func() (Applied, error) {
			x := s.broken()
			return func() (Applied, error) { return s.tools.Repair(ctx, x) }
		},
		"catch-up": func(s *stand) func() (Applied, error) {
			x := s.behind("new")
			return func() (Applied, error) { return s.tools.CatchUp(ctx, x) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStand(t)
			ask := apply(s)
			if err := os.Rename(filepath.Join(s.root, "links.json"), filepath.Join(s.root, "links.kept")); err != nil {
				t.Fatal(err)
			}
			start := s.git("app", "rev-parse", "HEAD")
			got, err := ask()
			if err != nil || got.Applied || !strings.HasPrefix(got.Why, "nothing was changed: forma link:") ||
				s.git("app", "rev-parse", "HEAD") != start {
				t.Fatal(got, err)
			}
			// After a change that was made, that cannot be said.
			if err := os.Rename(filepath.Join(s.root, "links.kept"), filepath.Join(s.root, "links.json")); err != nil {
				t.Fatal(err)
			}
			if got, err := ask(); err != nil || !got.Applied {
				t.Fatal(got, err)
			}
			if err := os.Remove(filepath.Join(s.root, "links.json")); err != nil {
				t.Fatal(err)
			}
			if got, err := ask(); err == nil {
				t.Fatal(got)
			}
		})
	}
}

// under lists the files and folders below a folder of the stand.
func (s *stand) under(name string) []string {
	s.t.Helper()
	root := filepath.Join(s.root, name)
	var out []string
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if p != root {
			out = append(out, strings.TrimPrefix(p, root+string(filepath.Separator)))
		}
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// stop runs an apply and sends its group a stop while the stand-in waits.
func (s *stand) stop(a asked) {
	s.t.Helper()
	cmd := s.process(a)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(s.root, "waiting")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			s.t.Fatal("nothing was applied", out.String())
		}
	}
	// The group this test made.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || !strings.Contains(out.String(), "it was stopped") {
		s.t.Fatal(err, out.String())
	}
}
