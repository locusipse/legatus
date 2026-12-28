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
		f, err := d.Find(ctx, r.dir, "desk", branch, commit)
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
	if f, err := d.Find(ctx, r.dir, "two", "main", changed); err != nil || f.State != Missing {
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
		uses := Uses(commands, [][]string{c.argv})
		if Limit(commands, c.argv, time.Minute) != c.limit || (uses[Heavy] == 1) != c.heavy {
			t.Error(c.argv, Limit(commands, c.argv, time.Minute), uses)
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
		`{"schema_version":1,"profiles":[{"repository":"desk","commands":[{"argv":["make"],"timeout_seconds":3601}]}]}`,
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
