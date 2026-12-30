//go:build darwin || linux

package links

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// designed is a project of a real forma: a library of one unit, in a home of
// its own.
type designed struct {
	t     *testing.T
	root  string
	tools Tools
	p     Project
}

const (
	unitID = "LIB-019a0000-0000-7000-8000-000000000001"
	sayIt  = "Say it in the design."
)

func newDesigned(t *testing.T) *designed {
	t.Helper()
	forma := os.Getenv("LGS_E2E_FORMA")
	if forma == "" {
		t.Skip("LGS_E2E_FORMA names no forma")
	}
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FORMA_HOME", filepath.Join(root, "forma"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@example.invalid")
	}
	d := &designed{t: t, root: root, tools: Tools{Forma: forma, Home: filepath.Join(root, "lgs")}}
	repo := filepath.Join(root, "desk")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	d.run(repo, "git", "init", "-q")
	d.run(repo, "git", "commit", "-q", "--allow-empty", "-m", "start")
	d.run(repo, forma, "project", "new", "--name", "desk")
	p, err := d.tools.Find(context.Background(), "desk")
	if err != nil {
		t.Fatal(err)
	}
	d.p = p
	products, _ := filepath.Glob(filepath.Join(p.Folder, "graph", "PROD-*"))
	if len(products) != 1 {
		t.Fatal("no product in", p.Folder)
	}
	system := "SYS-019a0000-0000-7000-8000-000000000000"
	d.node(system, "system", "shelf", filepath.Base(products[0]), map[string]any{"intent": "It is a shelf.", "invariants": []string{"A book is never lost."}})
	d.node(unitID, "library", "model", system, map[string]any{"intent": "It is a model.",
		"pattern": map[string]any{"name": "plain", "version": "1"}, "exposes": []any{map[string]any{"names": []string{"model"}}},
		"invariants": []string{"`true` succeeds"}})
	d.run(p.Folder, forma, "fmt", p.Folder)
	d.run(p.Folder, forma, "spec", p.Folder)
	d.commit()
	return d
}

func (d *designed) run(dir, name string, args ...string) string {
	d.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		d.t.Fatal(name, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (d *designed) git(args ...string) string { return d.run(d.p.Folder, "git", args...) }

func (d *designed) commit() {
	d.git("add", "--all")
	d.git("commit", "-q", "-m", "the graph")
}

func (d *designed) write(file, text string) {
	d.t.Helper()
	file = filepath.Join(d.p.Folder, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *designed) node(id, kind, name, parent string, more map[string]any) {
	d.t.Helper()
	m := map[string]any{"forma": "node", "version": 1, "id": id, "kind": kind, "name": name, "parent": parent, "files": []any{}}
	for k, v := range more {
		m[k] = v
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		d.t.Fatal(err)
	}
	d.write("graph/"+id+"/node.json", string(data))
}

func asking(edits ...DraftEdit) Asking {
	return Asking{Name: "silent-00000000-00000000", Text: "What is a model?\n", About: []string{unitID},
		Options: []string{sayIt, LeaveDesign}, Recommend: sayIt, Undo: "cheap", Edits: edits}
}

// forma writes and commits what is asked, and nothing of the person's.
func TestAQuestionIsCommittedByForma(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	d.write("mine.txt", "mine\n")
	for range 2 {
		if err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
			t.Fatal(err)
		}
	}
	if got := d.git("log", "--format=%s", "-2"); !strings.HasPrefix(got, "Ask: ") || strings.Count(got, "Ask: ") != 1 {
		t.Error(got)
	}
	asked, err := d.tools.Asked(ctx, d.p)
	if err != nil || len(asked) != 1 || asked[0].Kind != Question || asked[0].Units[0] != unitID {
		t.Fatal(asked, err)
	}
	// What the person writes into an open question stays uncommitted.
	file := filepath.Join(d.p.Folder, "graph", asked[0].ID, "text.md")
	if err := os.WriteFile(file, []byte("What is a model? My note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := d.git("rev-parse", "HEAD")
	if err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
		t.Fatal(err)
	}
	if got := d.git("status", "--porcelain"); d.git("rev-parse", "HEAD") != head || !strings.Contains(got, "text.md") || !strings.Contains(got, "mine.txt") {
		t.Error(got)
	}
}

// A change that forma takes is asked as a proposal, one that it refuses as a
// question.
func TestAChangeIsProposedByForma(t *testing.T) {
	ctx := context.Background()
	for edit, kind := range map[string]string{
		`{"intent":"It is a model, and says so."}`: Proposed,
		`{"intent":""}`: Question,
	} {
		t.Run(kind, func(t *testing.T) {
			d := newDesigned(t)
			start := d.git("rev-parse", "HEAD")
			for range 2 {
				if err := d.tools.Ask(ctx, d.p, []Asking{asking(DraftEdit{Node: unitID, Manifest: edit})}); err != nil {
					t.Fatal(err)
				}
			}
			asked, err := d.tools.Asked(ctx, d.p)
			if err != nil || len(asked) != 1 || asked[0].Kind != kind || !asked[0].Open() {
				t.Fatal(asked, err)
			}
			if got := d.git("rev-list", "--count", start+"..HEAD"); got != "1" || d.git("status", "--porcelain") != "" {
				t.Error(got, d.git("status", "--porcelain"))
			}
		})
	}
}

// answered asks, answers and gives the draft that follows the answer.
func (d *designed) answered() AnswerDraft {
	d.t.Helper()
	ctx := context.Background()
	if err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
		d.t.Fatal(err)
	}
	asked, err := d.tools.Asked(ctx, d.p)
	if err != nil || len(asked) != 1 {
		d.t.Fatal(asked, err)
	}
	d.run(d.p.Folder, d.tools.Forma, "record", "--answer", sayIt, d.p.Folder, asked[0].Name, "answered")
	d.commit()
	a, err := d.tools.Answers(ctx, d.p.ID, nil)
	if err != nil || len(a.Questions) != 1 || len(a.Nodes) != 1 {
		d.t.Fatal(a, err)
	}
	x := AnswerDraft{Draft: Draft{Project: d.p.ID, Digest: a.Digest, Why: "It was answered.",
		Edits: []DraftEdit{{Node: unitID, Manifest: `{"intent":"It is a model, and says so."}`}}}}
	return x
}

// The nodes a model is given, and so the digest of a draft, are the same bytes
// that an older lgs read from forma intake: a draft it made is still taken.
func TestANodeIsReadAsBefore(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	now, err := d.tools.NodesOf(ctx, d.p, []string{unitID})
	if err != nil || len(now) != 1 {
		t.Fatal(now, err)
	}
	err = d.tools.copied(ctx, d.p, func(folder string) error {
		old, err := d.tools.drop(ctx, folder, "lgs reads the graph.")
		if err != nil {
			return err
		}
		for _, n := range old.Nodes {
			if n.ID != unitID {
				continue
			}
			var all map[string]any
			if err := json.Unmarshal([]byte(n.Manifest), &all); err != nil {
				return err
			}
			part := map[string]any{}
			for _, k := range editable {
				if v, ok := all[k]; ok {
					part[k] = v
				}
			}
			m, err := json.Marshal(part)
			if got := (UsedBy{n.ID, n.Name, string(m), n.Text}); got != now[0] {
				t.Errorf("before %+v\nnow    %+v", got, now[0])
			}
			return err
		}
		t.Error("intake shows no such node")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The change that follows from an answer is one commit with the specs, and is
// made once though it is asked again.
func TestAnAnswerIsFollowedByOneCommit(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x := d.answered()
	start := d.git("rev-parse", "HEAD")
	v, err := d.tools.CheckAnswers(ctx, x)
	if err != nil || !v.OK {
		t.Fatal(v, err)
	}
	if d.git("rev-parse", "HEAD") != start || d.git("status", "--porcelain", "--untracked-files=all") != "" {
		t.Fatal("the check changed something")
	}
	ask := func() {
		t.Helper()
		if got, err := d.tools.FollowAnswers(ctx, x); err != nil || !got.Applied {
			t.Fatal(got, err)
		}
	}
	ask()
	after := d.git("rev-parse", "HEAD")
	files := d.git("diff", "--name-only", start, after)
	if d.git("rev-list", "--count", start+"..HEAD") != "1" || d.git("log", "-1", "--format=%s") != answersMessage ||
		!strings.Contains(files, "generated/specs/") || d.git("status", "--porcelain") != "" {
		t.Fatal(files, d.git("log", "--format=%s", start+"..HEAD"))
	}
	if a, err := d.tools.Answers(ctx, d.p.ID, nil); err != nil || len(a.Questions) != 0 {
		t.Fatal(a, err)
	}
	ask()
	if d.git("rev-parse", "HEAD") != after {
		t.Fatal("made twice")
	}
	// Changed since, it is still made while its decision is there.
	manifest := d.git("show", "HEAD:graph/"+unitID+"/node.json")
	d.write("graph/"+unitID+"/node.json", strings.Replace(manifest, "says so", "says it", 1)+"\n")
	d.commit()
	changed := d.git("rev-parse", "HEAD")
	ask()
	if d.git("rev-parse", "HEAD") != changed {
		t.Fatal("made twice")
	}
	// Taken back, and something else done since: forma says it was changed since,
	// and the decision is not there, so it is made again.
	d.git("reset", "-q", "--hard", after)
	d.git("revert", "--no-edit", after)
	system := "graph/SYS-019a0000-0000-7000-8000-000000000000/node.json"
	d.write(system, strings.Replace(d.git("show", "HEAD:"+system), "a shelf", "a long shelf", 1)+"\n")
	d.run(d.p.Folder, d.tools.Forma, "spec", d.p.Folder)
	d.commit()
	taken := d.git("rev-parse", "HEAD")
	ask()
	if a, err := d.tools.Answers(ctx, d.p.ID, nil); err != nil || len(a.Questions) != 0 || d.git("rev-parse", "HEAD") == taken {
		t.Fatal("answered as made, and it is not there", a, err)
	}
}

// A step that is stopped before forma made the change finds it not made, and
// makes it once.
func TestAFollowThatFailsOnceIsMadeOnce(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x := d.answered()
	start := d.git("rev-parse", "HEAD")
	real := d.tools.Forma
	wrapper := filepath.Join(d.root, "once")
	d.run(d.root, "sh", "-c", `printf '#!/bin/sh\nif [ "$1 $2" = "change apply" ] && rm "`+d.root+`/die" 2>/dev/null; then exit 2; fi\nexec "`+real+`" "$@"\n' >"`+wrapper+`" && chmod +x "`+wrapper+`" && : >"`+d.root+`/die"`)
	d.tools.Forma = wrapper
	if got, err := d.tools.FollowAnswers(ctx, x); err != nil || got.Applied || d.git("rev-parse", "HEAD") != start {
		t.Fatal(got, err)
	}
	for range 2 {
		if got, err := d.tools.FollowAnswers(ctx, x); err != nil || !got.Applied {
			t.Fatal(got, err)
		}
	}
	if got := d.git("rev-list", "--count", start+"..HEAD"); got != "1" {
		t.Fatal(got)
	}
}

// A spec the person changed is theirs: the draft is not shown, and nothing is
// written over.
func TestAPersonsSpecStopsTheCheck(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x := d.answered()
	specs, _ := filepath.Glob(filepath.Join(d.p.Folder, "generated", "specs", "*model*"))
	if len(specs) == 0 {
		t.Fatal("no spec")
	}
	if err := os.WriteFile(specs[0], []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := d.git("rev-parse", "HEAD")
	v, err := d.tools.CheckAnswers(ctx, x)
	if err != nil || v.OK || !v.Stale || !strings.Contains(v.Refused, "commit or restore it") {
		t.Fatal(v, err)
	}
	got, err := d.tools.FollowAnswers(ctx, x)
	if data, _ := os.ReadFile(specs[0]); err != nil || got.Applied || string(data) != "mine\n" || d.git("rev-parse", "HEAD") != head {
		t.Fatal(got, err)
	}
}
