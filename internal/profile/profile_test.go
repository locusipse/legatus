package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type repository struct {
	t   *testing.T
	dir string
}

func newRepository(t *testing.T) repository {
	t.Helper()
	r := repository{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repository) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatal(string(out))
	}
	return strings.TrimSpace(string(out))
}

func (r repository) commit(name, content string) string {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", name)
	return r.git("rev-parse", "HEAD")
}

func TestAProfileIsOutOfDateOnlyWhenAFileItWasDrawnFromChanges(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	made := r.commit("Makefile", "a")
	entry := Entry{Repository: "desk", Branch: "main", Commit: made, Files: map[string]string{"Makefile": r.git("rev-parse", made+":Makefile")}}
	d := Document{Profiles: []Entry{entry}}
	find := func(branch, commit string) Found {
		t.Helper()
		f, err := d.Find(ctx, r.dir, "desk", branch, commit, "")
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	other := r.commit("code.go", "package code")
	if f := find("main", other); f.State != Current {
		t.Fatal("another file:", f)
	}
	changed := r.commit("Makefile", "b")
	if f := find("main", changed); f.State != OutOfDate || !slices.Equal(f.Changed, []string{"Makefile"}) {
		t.Fatal("its file:", f)
	}
	// A new branch has that of the one it left, while the hashes match.
	r.git("checkout", "-q", "-b", "topic", other)
	if Branch(ctx, r.dir) != "topic" {
		t.Fatal(Branch(ctx, r.dir))
	}
	topic := r.commit("more.go", "package code")
	if f := find("topic", topic); f.State != Current || f.Entry.Branch != "main" {
		t.Fatal("a new branch:", f)
	}
	if f := find("topic", changed); f.State != OutOfDate {
		t.Fatal("a new branch after a change:", f)
	}
	if f, err := d.Find(ctx, r.dir, "two", "main", changed, ""); err != nil || f.State != Missing {
		t.Fatal(f, err)
	}
	// Among several that match, that made nearest in the history.
	near := entry
	near.Branch, near.Commit = "other", topic
	d.Profiles = append(d.Profiles, near)
	r.git("checkout", "-q", "-b", "next")
	if f := find("next", r.commit("again.go", "package code")); f.Entry.Branch != "other" {
		t.Fatal(f)
	}
}

func TestWhatAppliesToACommand(t *testing.T) {
	commands := []Command{{Argv: []string{"make"}, Heavy: true, TimeoutSeconds: 1800}, {Argv: []string{"make", "lint"}}}
	for _, c := range []struct {
		argv  []string
		heavy bool
		limit time.Duration
	}{
		{[]string{"make", "asan"}, true, 30 * time.Minute},
		{[]string{"make", "lint", "-k"}, false, time.Minute},
		{[]string{"makefile"}, false, time.Minute}, // words, not letters
		{[]string{"go", "test"}, false, time.Minute},
	} {
		if heavy := Match(commands, c.argv).Heavy; Limit(commands, c.argv, time.Minute) != c.limit || heavy != c.heavy {
			t.Error(c.argv, Limit(commands, c.argv, time.Minute), heavy)
		}
	}
}

func TestAFileThatCannotBeUsedIsNotWrittenOver(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(Path(folder)), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{
		`{"schema_version":1,"profiles":[{"repository":"desk","commands":[{"argv":["make"],"hevy":true}]}]}`,
		`{"schema_version":1,"profiles":[{"repository":"desk","commands":[{"argv":[]}]}]}`,
		`{"schema_version":1,"profiles":[{"repository":"desk","commands":[{"argv":["make"],"timeout_seconds":14101}]}]}`,
		`{"schema_version":2}`,
		`{"schema_version":1} {}`,
	} {
		if err := os.WriteFile(Path(folder), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Keep(folder, Entry{Repository: "desk"}); err == nil {
			t.Error("used:", content)
		}
		if left, _ := os.ReadFile(Path(folder)); string(left) != content {
			t.Error("written over:", content)
		}
	}
}

func TestTheStepsOfAnAssessment(t *testing.T) {
	r, folder := newRepository(t), t.TempDir()
	r.commit("Makefile", "asan:\n")
	r.commit("web/package.json", "{}")
	r.commit("vendor/x/Makefile", "no")
	commit := r.commit("main.go", "package main")
	design := func(context.Context, string) (Design, error) {
		return Design{Folder: folder, Repositories: map[string]string{"desk": r.dir},
			Commands: map[string][][]string{"desk": {{"make", "asan"}}}}, nil
	}
	run := func(step string, more map[string]any) map[string]any {
		t.Helper()
		in := map[string]any{"project": "PRJ-1", "repository": "desk", "branch": "main", "commit": commit}
		for k, v := range more {
			in[k] = v
		}
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Step(context.Background(), step, bytes.NewReader(data), &out, design); err != nil {
			t.Fatal(err)
		}
		answer := map[string]any{}
		if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		return answer
	}
	task, _ := run("assess-read", nil)["task"].(string)
	for _, want := range []string{`"task":"assess"`, `"path":"Makefile"`, `"path":"web/package.json"`, `"eval_commands":[["make","asan"]]`} {
		if !strings.Contains(task, want) {
			t.Error("no", want, "in", task)
		}
	}
	if strings.Contains(task, `"path":"vendor/x/Makefile"`) {
		t.Error("a vendored build file is given")
	}
	commands := []Command{{Argv: []string{"make"}, Heavy: true, TimeoutSeconds: 1800}}
	said, _ := run("assess-check", map[string]any{"commands": commands, "why": "It builds all."})["summary"].(string)
	for _, want := range []string{"Makefile, web/package.json", "make asan: heavy, at most 30m0s", "not committed"} {
		if !strings.Contains(said, want) {
			t.Error("no", want, "in", said)
		}
	}
	if refused := run("assess-check", map[string]any{"commands": []Command{{}}}); refused["ok"] != false {
		t.Error(refused)
	}
	if _, err := os.Stat(Path(folder)); err == nil {
		t.Fatal("written before it was approved")
	}
	run("assess-write", map[string]any{"commands": commands})
	d, err := Load(folder)
	want := map[string]string{"Makefile": r.git("rev-parse", commit+":Makefile"), "web/package.json": r.git("rev-parse", commit+":web/package.json")}
	if err != nil || len(d.Profiles) != 1 || !reflect.DeepEqual(d.Profiles[0].Files, want) || d.Profiles[0].Commit != commit {
		t.Fatal(d, err)
	}
}

// Of branches whose profiles match, that of the one this branch left: measured
// to where each stands now, not to where its profile was made.
func TestABranchGetsTheProfileOfTheBranchItLeft(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	made := r.commit("Makefile", "a")
	files := map[string]string{"Makefile": r.git("rev-parse", made+":Makefile")}
	of := func(branch, commit string) Entry {
		return Entry{Repository: "desk", Branch: branch, Commit: commit, Files: files}
	}
	r.commit("two.go", "2")
	r.commit("three.go", "3")
	r.git("checkout", "-q", "-b", "sibling")
	sibling := r.commit("sibling.go", "s")
	d := Document{Profiles: []Entry{of("sibling", sibling), of("main", made)}}
	find := func() string {
		t.Helper()
		f, err := d.Find(ctx, r.dir, "desk", "topic", r.git("rev-parse", "HEAD"), "")
		if err != nil || f.State != Current {
			t.Fatal(f, err)
		}
		return f.Entry.Branch
	}
	// topic leaves main where sibling did, and main has not moved.
	r.git("checkout", "-q", "-b", "topic", "main")
	r.commit("topic.go", "t")
	if got := find(); got != "main" {
		t.Error("main has not moved:", got)
	}
	// And later than sibling did, with main moved on since.
	r.git("checkout", "-q", "main")
	r.commit("four.go", "4")
	r.git("checkout", "-q", "-B", "topic")
	r.commit("topic.go", "t")
	r.git("checkout", "-q", "main")
	r.commit("five.go", "5")
	r.git("checkout", "-q", "topic")
	if got := find(); got != "main" {
		t.Error("main has moved:", got)
	}
	// A branch that is gone is measured to where its profile was made.
	d.Profiles = []Entry{of("gone", made), of("sibling", sibling)}
	if got := find(); got != "sibling" {
		t.Error("gone:", got)
	}
}

func TestBuildFilesTheProfileWasNotDrawnFrom(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	made := r.commit("Makefile", "a")
	entry := Entry{Files: map[string]string{"Makefile": r.git("rev-parse", made+":Makefile")}}
	r.commit("code.go", "package code")
	r.commit("vendor/x/CMakeLists.txt", "no")
	commit := r.commit("CMakeLists.txt", "add_test()")
	if added, err := Added(ctx, r.dir, commit, entry); err != nil || !slices.Equal(added, []string{"CMakeLists.txt"}) {
		t.Fatal(added, err)
	}
}

// JSON cannot keep a name that is not UTF-8, so one would never match again.
func TestABuildFileWhosePathIsNotUTF8IsNotDrawnFrom(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	r.commit("Makefile", "a")
	// Not every filesystem takes such a name: it is put in the index alone.
	r.git("update-index", "--add", "--cacheinfo", "100644,"+r.git("rev-parse", "HEAD:Makefile")+",d\xff/Makefile")
	r.git("commit", "-q", "-m", "odd")
	given, _, err := drawn(ctx, r.dir, r.git("rev-parse", "HEAD"))
	if err != nil || len(given) != 1 || given[0].Path != "Makefile" {
		t.Fatal(given, err)
	}
}

// A name that is used again, and a detached HEAD, do not take the profile of a
// branch that is gone.
func TestAnEntryIsABranchsOwnOnlyInItsHistory(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	made := r.commit("Makefile", "a")
	files := map[string]string{"Makefile": r.git("rev-parse", made+":Makefile")}
	of := func(branch, commit string) Entry {
		return Entry{Repository: "desk", Branch: branch, Commit: commit, Files: files}
	}
	find := func(d Document, branch, commit, merged string) Found {
		t.Helper()
		f, err := d.Find(ctx, r.dir, "desk", branch, commit, merged)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	// The first forma/build-1 is merged and deleted, main gets a profile of its
	// own, and a new forma/build-1 leaves it.
	r.git("checkout", "-q", "-b", "forma/build-1")
	dead := r.commit("one.go", "1")
	r.git("checkout", "-q", "main")
	r.git("merge", "-q", "--no-ff", "-m", "merge", "forma/build-1")
	r.git("branch", "-q", "-d", "forma/build-1")
	later := r.commit("two.go", "2")
	r.git("checkout", "-q", "-b", "forma/build-1")
	again := r.commit("three.go", "3")
	r.git("checkout", "-q", "main")
	d := Document{Profiles: []Entry{of("forma/build-1", dead), of("main", later)}}
	if f := find(d, "forma/build-1", again, later); f.State != Current || f.Entry.Branch != "main" {
		t.Error("a reused build branch:", f)
	}
	// One that lives, and is not merged, keeps its own.
	d.Profiles[0] = of("forma/build-1", again)
	if f := find(d, "forma/build-1", again, later); f.State != Current || f.Entry.Branch != "forma/build-1" {
		t.Error("its own:", f)
	}
	// A detached HEAD elsewhere does not take the entry of this one, and an
	// entry of its own name alone is said to be of another.
	d = Document{Profiles: []Entry{of("", again)}}
	if f := find(d, "", later, ""); f.State != Missing || !f.Stale {
		t.Error("a detached HEAD:", f)
	}
	d.Profiles = append(d.Profiles, of("main", later))
	if f := find(d, "", later, ""); f.State != Current || f.Entry.Branch != "main" {
		t.Error("a detached HEAD falls back:", f)
	}
}

// The files a draft was not given for its limits were there when it was made.
func TestOnlyFilesAddedSinceTheDraftAreSaid(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	for _, dir := range []string{"a", "b", "c", "d", "e"} {
		r.commit(dir+"/CMakeLists.txt", strings.Repeat("#", 17000))
	}
	commit := r.git("rev-parse", "HEAD")
	given, _, err := drawn(ctx, r.dir, commit)
	if err != nil || len(given) >= 5 {
		t.Fatal("the limit left none out:", len(given), err)
	}
	entry := Entry{Commit: commit, Files: map[string]string{}}
	for _, s := range given {
		entry.Files[s.Path] = s.hash
	}
	if added, err := Added(ctx, r.dir, commit, entry); err != nil || len(added) != 0 {
		t.Fatal("right after the draft:", added, err)
	}
	later := r.commit("f/CMakeLists.txt", "new")
	if added, err := Added(ctx, r.dir, later, entry); err != nil || !slices.Equal(added, []string{"f/CMakeLists.txt"}) {
		t.Fatal("added since:", added, err)
	}
}

// What the line about an added file advises: the entry is out of date and stays,
// and the next draft is given its commands, also from another branch.
func TestAMarkedEntryIsDraftedAgainWithItsCommands(t *testing.T) {
	r, folder, ctx := newRepository(t), t.TempDir(), context.Background()
	made := r.commit("Makefile", "a")
	commit := r.commit("CMakeLists.txt", "b")
	for _, e := range []Entry{
		{Repository: "desk", Branch: "other", Commit: made, Commands: []Command{{Argv: []string{"other"}}}},
		{Repository: "desk", Branch: "main", Commit: made, Commands: []Command{{Argv: []string{"edited"}, TimeoutSeconds: 3000}},
			Files: map[string]string{"Makefile": r.git("rev-parse", made+":Makefile"), "CMakeLists.txt": ""}},
	} {
		if err := Keep(folder, e); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Load(folder)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := d.Find(ctx, r.dir, "desk", "main", commit, ""); err != nil || f.State != OutOfDate {
		t.Fatal(f, err)
	}
	for _, branch := range []string{"main", "topic"} {
		task, err := stepInput{Repository: "desk", Branch: branch}.read(Design{Folder: folder}, nil, nil)
		if err != nil || !strings.Contains(task.(map[string]any)["task"].(string), `"previous_commands":[{"argv":["edited"],"timeout_seconds":3000}]`) {
			t.Error(branch, task, err)
		}
	}
}

// With a tag of its name, git's short name of a branch is heads/<name>.
func TestABranchWithATagOfItsNameKeepsItsName(t *testing.T) {
	r := newRepository(t)
	r.commit("a", "a")
	r.git("tag", "main")
	if got := Branch(context.Background(), r.dir); got != "main" {
		t.Fatal(got)
	}
}

// An amend or a rebase that changes no build file leaves a profile good.
func TestAnAmendOrARebaseKeepsTheProfile(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	r.commit("Makefile", "a")
	made := r.commit("one.go", "1")
	files := map[string]string{"Makefile": r.git("rev-parse", made+":Makefile")}
	of := func(branch, commit string) Entry {
		return Entry{Repository: "desk", Branch: branch, Commit: commit, Files: files}
	}
	find := func(d Document, branch string) Found {
		t.Helper()
		f, err := d.Find(ctx, r.dir, "desk", branch, r.git("rev-parse", "HEAD"), "")
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	r.git("commit", "-q", "--amend", "-m", "another message")
	if f := find(Document{Profiles: []Entry{of("main", made)}}, "main"); f.State != Current || f.Entry.Commit != made {
		t.Error("amended:", f)
	}
	// Another branch's distance is to where main stands now, not to the commit
	// that was amended away.
	r.git("checkout", "-q", "-b", "sibling")
	sibling := r.commit("sibling.go", "s")
	r.git("checkout", "-q", "-b", "topic", "main")
	r.commit("topic.go", "t")
	if f := find(Document{Profiles: []Entry{of("sibling", sibling), of("main", made)}}, "topic"); f.Entry.Branch != "main" {
		t.Error("measured after an amend:", f)
	}
	own := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "main")
	on := r.commit("two.go", "2")
	r.git("checkout", "-q", "topic")
	r.git("rebase", "-q", "main")
	if f := find(Document{Profiles: []Entry{of("main", on), of("topic", own)}}, "topic"); f.State != Current || f.Entry.Branch != "topic" {
		t.Error("rebased:", f)
	}
}

// A step that runs commands lasts four hours: a command is given all of them
// but what the step needs around it, and not a second more.
func TestTheLongestTimeACommandMayBeGiven(t *testing.T) {
	folder := t.TempDir()
	entry := func(seconds int) Entry {
		return Entry{Repository: "desk", Commit: strings.Repeat("0", 40),
			Commands: []Command{{Argv: []string{"make"}, TimeoutSeconds: seconds}}}
	}
	if err := Keep(folder, entry(14101)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(folder); err == nil {
		t.Fatal("14101 seconds were taken")
	}
	if err := os.Remove(Path(folder)); err != nil {
		t.Fatal(err)
	}
	if err := Keep(folder, entry(14100)); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(folder)
	if err != nil || doc.Profiles[0].Commands[0].TimeoutSeconds != 14100 {
		t.Fatal(doc, err)
	}
	if got := Limit(doc.Profiles[0].Commands, []string{"make", "asan"}, 5*time.Minute); got != 3*time.Hour+55*time.Minute {
		t.Error("the covered command has", got)
	}
	if got := Limit(doc.Profiles[0].Commands, []string{"test"}, 5*time.Minute); got != 5*time.Minute {
		t.Error("one that is not covered has", got)
	}
}
