//go:build darwin || linux

package links

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		if _, err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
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
	if _, err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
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
				if _, err := d.tools.Ask(ctx, d.p, []Asking{asking(DraftEdit{Node: unitID, Manifest: edit})}); err != nil {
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
	if _, err := d.tools.Ask(ctx, d.p, []Asking{asking()}); err != nil {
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

// answering has forma answer one of its change commands with out and code, and
// pass every other command on.
func (d *designed) answering(verb, out string, code int) {
	d.t.Helper()
	forma := filepath.Join(d.t.TempDir(), "forma")
	script := "#!/bin/sh\nif [ \"$1 $2\" = 'change " + verb + "' ]; then cat <<'END'\n" + out + "\nEND\nexit " + strconv.Itoa(code) +
		"\nfi\nexec '" + os.Getenv("LGS_E2E_FORMA") + "' \"$@\"\n"
	if err := os.WriteFile(forma, []byte(script), 0o755); err != nil {
		d.t.Fatal(err)
	}
	d.tools.Forma = forma
}

func refusing(kind string) string {
	return `{"forma":"change","version":1,"refused":"` + kind + `","why":"an earlier change was cut short in DIR"}`
}

// Only edits are a draft's fault: any other refusal would be that of the next
// draft too.
func TestARefusalNoDraftCuresEndsTheAttempt(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x := d.answered()
	for kind, ends := range map[string]bool{"edits": false, "cut-short": true, "uncommitted": true, "graph-changed": true, "files-changed": true} {
		d.answering("try", refusing(kind), 1)
		got, err := d.tools.CheckAnswers(ctx, x)
		if err != nil || got.OK || got.Stale != ends {
			t.Error(kind, got, err)
		}
	}
}

func TestNothingWasChangedIsSaidOnlyWhenItIsTrue(t *testing.T) {
	ctx := context.Background()
	for kind, unchanged := range map[string]bool{"cut-short": false, "files-changed": true} {
		d := newDesigned(t)
		x := d.answered()
		d.answering("apply", refusing(kind), 1)
		got, err := d.tools.FollowAnswers(ctx, x)
		if err != nil || got.Applied || !strings.Contains(got.Why, "cut short") || strings.Contains(got.Why, "nothing was changed") != unchanged {
			t.Error(kind, got, err)
		}
	}
}

func TestAnAnswerOfNotAppliedIsNotApplied(t *testing.T) {
	d := newDesigned(t)
	x := d.answered()
	d.answering("apply", `{"forma":"change","version":1,"graph":"g","applied":false}`, 0)
	got, err := d.tools.FollowAnswers(context.Background(), x)
	if err != nil || got.Applied || got.Why == "" {
		t.Fatal(got, err)
	}
}

// The change was made, and forma fails when it is asked again.
func TestAReplayThatFailsFindsTheChangeMade(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x := d.answered()
	if got, err := d.tools.FollowAnswers(ctx, x); err != nil || !got.Applied {
		t.Fatal(got, err)
	}
	head := d.git("rev-parse", "HEAD")
	d.answering("apply", "", 2)
	got, err := d.tools.FollowAnswers(ctx, x)
	if err != nil || !got.Applied || d.git("rev-parse", "HEAD") != head {
		t.Fatal(got, err)
	}
}

// specOfAnotherUnit gives the draft that follows an answer, with a spec left
// uncommitted that holds what the change writes: that of a unit whose change
// was committed without it. It names that spec.
func (d *designed) specOfAnotherUnit() (AnswerDraft, string) {
	t := d.t
	t.Helper()
	ctx := context.Background()
	clock := "LIB-019a0000-0000-7000-8000-000000000002"
	of := func(intent string) map[string]any {
		return map[string]any{"intent": intent, "pattern": map[string]any{"name": "plain", "version": "1"},
			"exposes": []any{map[string]any{"names": []string{"clock"}}}, "invariants": []string{"`true` succeeds"}}
	}
	d.node(clock, "library", "clock", "SYS-019a0000-0000-7000-8000-000000000000", of("It is a clock."))
	d.run(d.p.Folder, d.tools.Forma, "fmt", d.p.Folder)
	d.run(d.p.Folder, d.tools.Forma, "spec", d.p.Folder)
	d.commit()
	x := d.answered()
	d.node(clock, "library", "clock", "SYS-019a0000-0000-7000-8000-000000000000", of("It tells the time."))
	d.run(d.p.Folder, d.tools.Forma, "fmt", d.p.Folder)
	d.commit()
	d.run(d.p.Folder, d.tools.Forma, "spec", d.p.Folder)
	if !strings.Contains(d.git("status", "--porcelain"), "clock") {
		t.Fatal("no spec is left uncommitted:", d.git("status", "--porcelain"))
	}
	a, err := d.tools.Answers(ctx, d.p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	x.Digest = a.Digest
	return x, "generated/specs/shelf.clock.md"
}

// A spec that is not committed and holds what the change writes stops nothing:
// the person ran forma spec after a change of another unit that was committed
// without its spec.
func TestASpecThatIsWhatWouldBeWrittenStopsNothing(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x, _ := d.specOfAnotherUnit()
	a, err := d.tools.Answers(ctx, d.p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.tools.Blocked(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := d.tools.CheckAnswers(ctx, x)
	if err != nil || !got.OK {
		t.Fatal(got, err)
	}
	if applied, err := d.tools.FollowAnswers(ctx, x); err != nil || !applied.Applied || d.git("status", "--porcelain") != "" {
		t.Fatal(applied, err, d.git("status", "--porcelain"))
	}
}

// A spec that the person changed is found before a draft is paid for.
func TestAPersonsSpecIsFoundBeforeADraft(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	d.answered()
	a, err := d.tools.Answers(ctx, d.p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.tools.Blocked(ctx, a); err != nil {
		t.Fatal(err)
	}
	specs, err := filepath.Glob(filepath.Join(d.p.Folder, "generated", "specs", "*model*.md"))
	if err != nil || len(specs) != 1 {
		t.Fatal(specs, err)
	}
	if err := os.WriteFile(specs[0], []byte("MY EDIT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := d.git("rev-parse", "HEAD")
	err = d.tools.Blocked(ctx, a)
	if err == nil || !strings.Contains(err.Error(), filepath.Base(specs[0])) || !strings.Contains(err.Error(), "not committed") {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(specs[0]); string(now) != "MY EDIT\n" || d.git("rev-parse", "HEAD") != head {
		t.Error("lost, or something was committed")
	}
}

// A question that an earlier try wrote and did not commit, asked now in other
// words, stays as it is, and it is reported.
func TestAQuestionLeftUncommittedInOtherWordsIsReported(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	earlier := asking()
	set, err := json.Marshal(map[string]any{"name": earlier.Name, "text": "In earlier words.\n", "about": earlier.About,
		"options": earlier.Options, "recommend": earlier.Recommend, "undo": earlier.Undo})
	if err != nil {
		t.Fatal(err)
	}
	d.run(d.p.Folder, "sh", "-c", `printf %s "$1" | "$2" ask --json "$3" -`, "sh", string(set), d.tools.Forma, d.p.Folder)
	head := d.git("rev-parse", "HEAD")
	left, err := d.tools.Ask(ctx, d.p, []Asking{asking()})
	if err != nil || len(left) != 1 || left[0] != earlier.Name {
		t.Fatal(left, err)
	}
	if d.git("rev-parse", "HEAD") != head || d.git("status", "--porcelain") == "" {
		t.Error("committed unasked")
	}
	// In the same words forma commits it, and there is nothing to say.
	earlier.Text = "In earlier words.\n"
	if left, err := d.tools.Ask(ctx, d.p, []Asking{earlier}); err != nil || len(left) != 0 || d.git("status", "--porcelain") != "" {
		t.Error(left, err, d.git("status", "--porcelain"))
	}
}

// A change that forma cannot put back is said in its words.
func TestAHalfMadeChangeIsSaidInFormasWords(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	if err := d.tools.HalfMade(ctx, d.p); err != nil {
		t.Fatal(err)
	}
	d.answering("try", refusing("cut-short"), 1)
	if err := d.tools.HalfMade(ctx, d.p); err == nil || !strings.Contains(err.Error(), "cut short in DIR") {
		t.Fatal(err)
	}
}

// testdata/older is a project with an answered question, and what an lgs before
// forma's change commands read of it and kept of its draft, with the project at
// /projects/desk. A build that waits across the update holds such a draft: the
// same is read now, and the draft is taken.
func TestADraftOfAnOlderLgsIsStillTaken(t *testing.T) {
	ctx := context.Background()
	older := func(name string, into any) {
		data, err := os.ReadFile(filepath.Join("testdata", "older", name))
		if err == nil {
			err = json.Unmarshal(data, into)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var was Answers
	var x AnswerDraft
	older("answers.json", &was)
	older("draft.json", &x)

	d := newDesigned(t)
	home := filepath.Join(t.TempDir(), "forma")
	folder := filepath.Join(home, "projects", "desk")
	if err := os.CopyFS(folder, os.DirFS(filepath.Join("testdata", "older", "project"))); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "--all"}, {"commit", "-q", "-m", "the graph"}} {
		d.run(folder, "git", args...)
	}
	t.Setenv("FORMA_HOME", home)

	now, err := d.tools.Answers(ctx, was.Project.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The digest holds the folder, which is this run's.
	at := now
	at.Project.Folder, at.Digest = was.Project.Folder, ""
	if got := digest(at); got != x.Digest {
		a, _ := json.Marshal(at)
		b, _ := json.Marshal(was)
		t.Fatalf("the digest is %s, not %s:\n%s\nwas\n%s", got, x.Digest, a, b)
	}
	x.Project, x.Digest = was.Project.ID, now.Digest
	if got, err := d.tools.CheckAnswers(ctx, x); err != nil || !got.OK {
		t.Fatal(got, err)
	}
	if got, err := d.tools.FollowAnswers(ctx, x); err != nil || !got.Applied {
		t.Fatal(got, err)
	}
}

// The copy a change is tried in commits as the project does, also with an
// identity that only the project's repository holds.
func TestACopyCommitsAsTheProjectDoes(t *testing.T) {
	ctx := context.Background()
	d := newDesigned(t)
	x, dirty := d.specOfAnotherUnit()
	// Nothing but the repository says who commits, and git guesses nothing.
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n\tuseConfigOnly = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	d.git("config", "user.name", "t")
	d.git("config", "user.email", "t@example.invalid")
	got, err := d.tools.CheckAnswers(ctx, x)
	if err != nil || !got.OK {
		t.Fatal(dirty, got, err)
	}
}

// A copy in which the change cannot be made says why the specs are not compared.
func TestASpecThatCannotBeComparedSaysWhy(t *testing.T) {
	d := newDesigned(t)
	x, dirty := d.specOfAnotherUnit()
	d.answering("apply", refusing("other-changed"), 1)
	got, err := d.tools.CheckAnswers(context.Background(), x)
	if err != nil || got.OK || !got.Stale || !strings.Contains(got.Refused, dirty) ||
		!strings.Contains(got.Refused, "could not be made in a copy (an earlier change was cut short in DIR)") {
		t.Fatal(got, err)
	}
}
