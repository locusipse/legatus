//go:build darwin || linux

package build

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/fakeforma"
	"github.com/locusipse/legatus/internal/profile"
)

// A workflow runs each command of an eval itself, in a working copy that one
// step makes and another removes.

// took writes files in the unit's worktree and takes its work.
func (b *bench) took(unit string, files map[string]string) map[string]any {
	b.t.Helper()
	worktree := b.step("prepare", unit)["worktree"].(string)
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(content), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
	taken := b.step("take", unit)
	return map[string]any{"base": taken["base"], "tree": taken["tree"]}
}

// split commits what try checked, as a workflow that runs the commands does.
func split(w tried) map[string]any {
	w.outcomes["split"] = true
	return w.commit()
}

func profiled(t *testing.T, e profile.Entry) string {
	t.Helper()
	data, err := json.Marshal(map[string]profile.Entry{e.Repository: e})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestACopyIsMadeForOneEvalAndRemoved(t *testing.T) {
	b := newBench(t)
	b.plan("")
	at := b.took("model", map[string]string{"model.txt": "book\n"})
	profiles := profiled(t, profile.Entry{Repository: "desk",
		Commands: []profile.Command{{Argv: []string{"test"}, Heavy: true, TimeoutSeconds: 60}}})
	copied := b.step("copy", "model", at, map[string]any{"eval": modelID + ":invariant:1", "profiles": profiles})
	dir := copied["dir"].(string)
	if content, err := os.ReadFile(filepath.Join(dir, "model.txt")); err != nil || string(content) != "book\n" {
		t.Fatal(string(content), err)
	}
	// The folder is named as the run's worktree, the work folder, sees it.
	work, err := filepath.EvalSymlinks(filepath.Join(b.tools.Home, "work"))
	if err != nil || filepath.Join(work, copied["cwd"].(string)) != dir {
		t.Fatal(copied["cwd"], dir, err)
	}
	command := copied["commands"].([]any)[0].(map[string]any)
	if command["heavy"] != true || command["deadline_ms"] != 60000.0 || command["argv"].([]any)[0] != "test" {
		t.Fatal(command)
	}
	if copied["checked"] == "" || copied["commit"] == "" {
		t.Fatal(copied)
	}
	// No part of its path is a name a repository or a unit gave.
	if !regexp.MustCompile(`^builds/PRJ-app/forma-build-1/check-[0-9]+/tree$`).MatchString(copied["cwd"].(string)) {
		t.Fatal(copied["cwd"])
	}
	// Each copy is its own, also of the same commit, so a step that is asked
	// again, by this run or another, never meets an earlier one.
	again := b.step("copy", "model", map[string]any{"commit": copied["commit"], "eval": modelID + ":invariant:1"})
	if again["dir"] == dir || again["commit"] != copied["commit"] || again["checked"] != copied["checked"] {
		t.Fatal(again)
	}
	b.step("remove", "", map[string]any{"dir": dir})
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Fatal("still there", err)
	}
	if left := gitIn(t, b.code, "worktree", "list"); strings.Contains(left, dir) {
		t.Fatal(left)
	}
	// Nothing else is removed, whatever is named.
	for _, other := range []string{b.code, filepath.Dir(filepath.Dir(again["dir"].(string))), again["dir"].(string) + "/.."} {
		refusedAs(t, b.step("remove", "", map[string]any{"dir": other}), "worktree")
		if _, err := os.Stat(other); err != nil {
			t.Fatal(other, err)
		}
	}
}

// A program is called by the file PATH finds, since a run may be granted
// another of the same name.
func TestACopyCallsAProgramByItsPath(t *testing.T) {
	b := newBench(t)
	b.plan("")
	at := b.took("model", map[string]string{"model.txt": "book\n"})
	test, err := exec.LookPath("test")
	if err != nil {
		t.Fatal(err)
	}
	copied := b.step("copy", "model", at, map[string]any{"eval": modelID + ":invariant:1", "path": os.Getenv("PATH")})
	command := copied["commands"].([]any)[0].(map[string]any)
	if command["program"] != test || command["argv"].([]any)[0] != "test" {
		t.Fatal(command)
	}
}

// The workflow gives a copy its repository's profile, which it asks for here.
func TestAUnitSaysItsRepository(t *testing.T) {
	b := newBench(t)
	b.plan("")
	if got := b.step("unit", "model")["repository"]; got != "desk" {
		t.Fatal(got)
	}
}

// What the commands did reads as it did when lgs ran them.
func TestResultsOfCommandsAsOneEntryPerEval(t *testing.T) {
	b := newBench(t)
	answer := b.step("results", "", given(t, `{"ran":[
		{"id":"a","commands":[{"argv":["make","test"],"passed":true,"exit_status":0}]},
		{"id":"b","commands":[{"argv":["true"],"passed":true},{"argv":["make","lint"],"exit_status":2,"output":"bad line\n"}]},
		{"id":"c","commands":[{"argv":["sleep","9"],"timed_out":true,"deadline_ms":2000,"output":""}]},
		{"id":"d","commands":[{"argv":["x"],"error":"spawn_failed"}]},
		{"id":"e","commands":[{"argv":["x"],"exit_status":null,"signal":9}]}]}`))
	var got []string
	for _, r := range answer["results"].([]any) {
		r := r.(map[string]any)
		got = append(got, r["id"].(string)+" "+r["status"].(string)+" "+r["detail"].(string))
	}
	want := []string{
		"a pass `make test` succeeded",
		"b fail `true` succeeded\n`make lint` failed: exit status 2\nbad line",
		"c fail `sleep 9` did not end in 2s",
		"d fail `x` could not be run: spawn_failed",
		"e fail `x` was ended by signal 9",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
}

func TestACommitAsksForACheckFirstWhenTheBranchMoved(t *testing.T) {
	b := newBench(t)
	b.add("notes", command("LIB-notes:invariant:1", "test ! -f model.txt"))
	b.add("index", command("LIB-index:invariant:1", "test -f index.txt"))
	b.plan("")
	model := b.try("model", map[string]string{"model.txt": "Book\n"}, `[]`)
	index := b.try("index", map[string]string{"index.txt": "i\n"}, `[]`)
	if made := split(model); made["commit"] == nil {
		t.Fatal("the branch did not move since the check", made)
	}
	asked := split(index)
	tip := gitIn(t, b.code, "rev-parse", b.branch)
	if asked["recheck"] == nil || asked["commit"] != nil || asked["evals"].([]any)[0] != "LIB-index:invariant:1" {
		t.Fatal(asked)
	}
	if gitIn(t, b.code, "rev-parse", asked["recheck"].(string)+"^") != tip {
		t.Fatal("not a commit on the tip")
	}
	// Checked there, it is committed.
	index.outcomes["checked"], index.outcomes["rechecked"] = asked["checked"], true
	if made := split(index); made["commit"] == nil {
		t.Fatal(made)
	}
}

func TestARecordIsAskedForTwice(t *testing.T) {
	b := newBench(t)
	b.plan("")
	b.built("model", map[string]string{"model.txt": "Book\n"}, `[]`)
	b.built("search", map[string]string{"search.txt": "s\n"}, searchVerdicts)
	first := b.step("record", "", map[string]any{"split": true})
	if loaded, _ := b.loaded(); len(loaded) != 0 {
		t.Fatal("recorded before the commands ran")
	}
	run := first["run"].([]any)[0].(map[string]any)
	tip := gitIn(t, b.code, "rev-parse", b.branch)
	eval := run["evals"].([]any)[0].(map[string]any)
	if run["repository"] != "desk" || run["commit"] != tip || eval["unit"] != "model" || eval["eval"] != modelID+":invariant:1" {
		t.Fatal(first)
	}
	ran := []any{map[string]any{"id": eval["eval"], "status": "fail", "detail": "`test -f model.txt` failed: exit status 1", "at": tip}}
	second := b.step("record", "", map[string]any{"split": true, "ran": ran})
	if second["run"] != nil || second["fail"] != 1.0 || len(second["broken"].([]any)) != 1 {
		t.Fatal(second)
	}
}

// What a run may run is fixed when it starts: a bare name is approved only as
// the very program that PATH finds for it.
func TestAPlanWithAProgramThatWasNotGivenBuildsNothing(t *testing.T) {
	b := newBench(t)
	b.unit("search").Evals = append(b.unit("search").Evals, command("LIB-search:invariant:2", "make test"))
	b.save()
	found, other := t.TempDir(), t.TempDir()
	for _, path := range []string{filepath.Join(found, "make"), filepath.Join(found, "test"), filepath.Join(other, "make")} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	planIt := func(programs ...any) map[string]any {
		answer, err := b.call("plan", map[string]any{"project": "PRJ-app", "max_cost_usd": 10, "programs": programs,
			"path": found + string(os.PathListSeparator) + other})
		if err != nil {
			t.Fatal(err)
		}
		return answer
	}
	lgs, check, make := "/h/bin/lgs", filepath.Join(found, "test"), filepath.Join(found, "make")
	for _, given := range [][]any{{lgs, check}, {lgs, check, filepath.Join(other, "make")}} {
		refused := planIt(given...)
		refusedAs(t, refused, "unprofiled")
		if why := refused["why"].(string); !strings.Contains(why, "make") || !strings.Contains(why, "next lgs build") {
			t.Fatal(why)
		}
	}
	if answer := planIt(lgs, check, make); answer["refused"] != nil {
		t.Fatal(answer)
	}
}

// A script of the repository is run and approved by the project, the
// repository and its path in the copy.
func TestAScriptIsNamedByItsProjectAndRepository(t *testing.T) {
	for argv0, want := range map[string]string{
		"make": "make", "/usr/bin/make": "/usr/bin/make",
		"./scripts/check": "PRJ-app/desk:./scripts/check", "scripts/check": "PRJ-app/desk:./scripts/check",
	} {
		if got, err := ProgramName("PRJ-app", "desk", argv0); err != nil || got != want {
			t.Error(argv0, got, err)
		}
	}
	for _, argv0 := range []string{"../check", "./a/../../check", "a/.."} {
		if got, err := ProgramName("PRJ-app", "desk", argv0); err == nil {
			t.Error(argv0, got)
		}
	}
}

// No copy is removed while a command still works in it: Centurion and the
// command hold a shared lock on the folder.
func TestACopyInUseIsNotRemoved(t *testing.T) {
	b := newBench(t)
	b.plan("")
	at := b.took("model", map[string]string{"model.txt": "book\n"})
	dir := b.step("copy", "model", at, map[string]any{"eval": modelID + ":invariant:1"})["dir"].(string)
	held, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	was := copyWait
	copyWait = 300 * time.Millisecond
	defer func() { copyWait = was }()
	if left := b.step("remove", "", map[string]any{"dir": dir}); left["left"] != dir {
		t.Fatal(left)
	}
	if kept := b.step("clean", "")["kept"].([]any); len(kept) != 1 || kept[0] != dir {
		t.Fatal(kept)
	}
	if err := b.tools.Tidy(context.Background(), "PRJ-app"); err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatal("not named:", err)
	}
	// Also one that git no longer takes for a working copy.
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if kept := b.step("clean", "")["kept"].([]any); len(kept) != 1 || kept[0] != dir {
		t.Fatal(kept)
	}
	if _, err := os.Stat(filepath.Join(dir, "model.txt")); err != nil {
		t.Fatal("removed under a command", err)
	}
	held.Close()
	b.step("clean", "")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("still there", err)
	}
}

// locked makes folders that let nothing be removed from them, and gives them
// back when the test ends, so that it can clean up after itself.
func locked(t *testing.T, dirs ...string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root removes from any folder")
	}
	for _, dir := range dirs {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	}
}

func (b *bench) copied() string {
	b.t.Helper()
	at := b.took("model", map[string]string{"model.txt": "book\n"})
	return b.step("copy", "model", at, map[string]any{"eval": modelID + ":invariant:1"})["dir"].(string)
}

// A command may leave folders nothing can be removed from, as a module cache
// does. Only what is inside the copy is made writable: nothing through a link.
func TestACopyWithReadOnlyFoldersIsRemoved(t *testing.T) {
	b := newBench(t)
	b.plan("")
	dir := b.copied()
	outside := realDir(t)
	for _, folder := range []string{filepath.Join(dir, "cache", "mod"), outside} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "f"), nil, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "cache", "out")); err != nil {
		t.Fatal(err)
	}
	locked(t, filepath.Join(dir, "cache", "mod"), filepath.Join(dir, "cache"), outside, dir)
	if answer := b.step("remove", "", map[string]any{"dir": dir}); len(answer) != 0 {
		t.Fatal(answer)
	}
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Fatal("still there", err)
	}
	if st, err := os.Stat(outside); err != nil || st.Mode().Perm() != 0o500 {
		t.Fatal("changed through a link", st.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(outside, "f")); err != nil {
		t.Fatal(err)
	}
}

// A copy that cannot be removed is left and named, and is no unit's failure;
// git lists it no longer.
func TestACopyThatCannotBeRemovedIsLeft(t *testing.T) {
	b := newBench(t)
	b.plan("")
	dir := b.copied()
	// The folder around the copy is not the copy's to change.
	locked(t, filepath.Dir(dir))
	answer := b.step("remove", "", map[string]any{"dir": dir})
	if answer["stuck"] != dir || !strings.Contains(answer["why"].(string), "permission denied") {
		t.Fatal(answer)
	}
	if left := gitIn(t, b.code, "worktree", "list"); strings.Contains(left, "check-") {
		t.Fatal(left)
	}
}

func TestACleanUpLeavesWhatCannotBeRemoved(t *testing.T) {
	b := newBench(t)
	b.plan("")
	dir := b.copied()
	folder := filepath.Dir(filepath.Dir(dir))
	locked(t, filepath.Dir(folder))
	kept := b.step("clean", "")["kept"].([]any)
	if len(kept) != 1 || kept[0] != folder {
		t.Fatal(kept)
	}
	if left := gitIn(t, b.code, "worktree", "list"); strings.Contains(left, "check-") {
		t.Fatal(left)
	}
}

// Every run may start its own lgs without asking, and it can run any command,
// so no command of a project may come to it: not by its name, its path or a
// link. A script of the repository is asked about, whatever it is called.
func TestACommandOfAProjectMayNotRunTheRunsLgs(t *testing.T) {
	b := newBench(t)
	home := realDir(t)
	own := filepath.Join(home, "lgs")
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, filepath.Join(home, "wrap")); err != nil {
		t.Fatal(err)
	}
	b.tools.Self = own
	// Another program of that name, by its path: granted, the run would have two
	// for the bare word its steps are started by.
	other := filepath.Join(realDir(t), "lgs")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, word := range []string{"lgs", own, "wrap", filepath.Join(home, "wrap"), other} {
		b.unit("search").Evals = []fakeforma.Eval{command(fmt.Sprintf("LIB-search:invariant:%d", i+1), word+" update")}
		b.save()
		refused, err := b.call("plan", map[string]any{"project": "PRJ-app", "max_cost_usd": 10, "path": home,
			"programs": []any{own, filepath.Join(home, "wrap"), other, "/usr/bin/test"}})
		if err != nil {
			t.Fatal(err)
		}
		why, _ := refused["why"].(string)
		if refused["refused"] != "unprofiled" || !strings.Contains(why, word) || !strings.Contains(why, "by its path") {
			t.Error(word, refused)
		}
		if !RunsLgs(word, home, own) {
			t.Error("not seen:", word)
		}
	}
	for _, word := range []string{"./scripts/lgs", "scripts/lgs", "test"} {
		if RunsLgs(word, "/usr/bin", own) {
			t.Error("refused:", word)
		}
	}
}

// One build's folder that stays keeps no other from being removed.
func TestTidyGoesOnPastAFolderThatStays(t *testing.T) {
	b := newBench(t)
	b.plan("")
	dir := b.copied()
	held, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	was := copyWait
	copyWait = 100 * time.Millisecond
	defer func() { copyWait = was }()
	next := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(dir))), "forma-build-2")
	if err := os.MkdirAll(filepath.Join(next, "unit-x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.tools.Tidy(context.Background(), "PRJ-app"); err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatal("not named:", err)
	}
	if _, err := os.Stat(next); !os.IsNotExist(err) {
		t.Fatal("still there", err)
	}
}
