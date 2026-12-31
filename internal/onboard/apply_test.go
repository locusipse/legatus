package onboard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/testenv"
	"github.com/locusipse/legatus/internal/tool"
)

const fakeEnv = "LGS_TEST_FAKE_FORMA"

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) != "" {
		if err := fakeForma(os.Args[1:]); err != nil {
			os.Stderr.WriteString("forma: " + err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	testenv.Clear()
	os.Exit(m.Run())
}

// fakeForma does what the work asks of forma, keeping its projects in a file
// of its home.
func fakeForma(args []string) error {
	home := os.Getenv("FORMA_HOME")
	state := home + "/state.json"
	var projects []Project
	if data, err := os.ReadFile(state); err == nil {
		if err := json.Unmarshal(data, &projects); err != nil {
			return err
		}
	}
	save := func() error {
		data, _ := json.Marshal(projects)
		if err := os.MkdirAll(home, 0o755); err != nil {
			return err
		}
		return os.WriteFile(state, data, 0o644)
	}
	// stop asks the caller to stop while its command runs, which then fails.
	stop := func(name string) error {
		if os.Getenv("LGS_TEST_STOP") != name {
			return nil
		}
		if err := syscall.Kill(os.Getppid(), syscall.SIGTERM); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)
		return errors.New("busy")
	}
	add := func(p *Project, as, dir string) error {
		if err := stop(filepath.Base(dir)); err != nil {
			return err
		}
		if no := os.Getenv("LGS_TEST_REFUSE"); no != "" && filepath.Base(dir) == no {
			return errors.New("refused")
		}
		for _, x := range projects {
			if holds(x, dir) {
				return errors.New("held")
			}
		}
		p.Repositories = append(p.Repositories, struct {
			Name   string `json:"name"`
			Remote string `json:"remote"`
			Path   string `json:"path"`
		}{Name: as, Path: dir})
		return nil
	}
	verb := args[0] + " " + args[1]
	switch {
	case verb == "project list":
		if projects == nil {
			projects = []Project{}
		}
		return json.NewEncoder(os.Stdout).Encode(projects)
	case verb == "project new": // --name N --as R dir
		p := Project{ID: "PRJ-" + args[3], Name: args[3], Folder: home + "/projects/" + args[3]}
		if slices.ContainsFunc(projects, func(x Project) bool { return strings.EqualFold(x.Name, p.Name) }) {
			return errors.New("a project of that name exists")
		}
		if err := add(&p, args[5], args[6]); err != nil {
			return err
		}
		if err := os.MkdirAll(p.Folder+"/graph", 0o755); err != nil {
			return err
		}
		ctx := context.Background()
		for _, a := range [][]string{{"init", "--quiet"}, {"commit", "--quiet", "--allow-empty", "-m", "Create project " + p.Name}} {
			if _, err := tool.GitRead(ctx, p.Folder, nil, a...); err != nil {
				return err
			}
		}
		projects = append(projects, p)
		return save()
	case verb == "project add": // --as R id dir
		i := slices.IndexFunc(projects, func(x Project) bool { return x.ID == args[4] || x.Name == args[4] })
		if i < 0 {
			return errors.New("no such project")
		}
		if err := add(&projects[i], args[3], args[5]); err != nil {
			return err
		}
		return save()
	case args[0] == "query" && args[2] == "inbox":
		drops, _ := filepath.Glob(args[1] + "/graph/DROP-*/name")
		var inbox []map[string]string
		for _, d := range drops {
			name, _ := os.ReadFile(d)
			inbox = append(inbox, map[string]string{"id": filepath.Base(filepath.Dir(d)), "name": string(name)})
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"inbox": inbox})
	case args[0] == "drop": // --name N folder -
		text, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		if err := stop(args[2]); err != nil {
			return err
		}
		if no := os.Getenv("LGS_TEST_REFUSE_DROP"); no != "" && args[2] == no {
			return errors.New("refused")
		}
		// As forma, which takes no dot in a drop's name.
		if strings.Contains(args[2], ".") {
			return errors.New(`"` + args[2] + `" cannot be a name`)
		}
		node := args[3] + "/graph/DROP-" + tool.Digest(args[2])[:8]
		if err := os.Mkdir(node, 0o755); err != nil {
			return errors.New(`the name "` + args[2] + `" is already used by it`)
		}
		if err := os.WriteFile(node+"/text.md", text, 0o644); err != nil {
			return err
		}
		return os.WriteFile(node+"/name", []byte(args[2]), 0o644)
	}
	return errors.New("unknown command " + verb)
}

// tools are the programs of a test: forma and planar as built, when the test
// names them, else the stand-in and no planar.
func testTools(t *testing.T, root string) Tools {
	t.Helper()
	forma, planar := os.Getenv("LGS_E2E_FORMA"), os.Getenv("LGS_E2E_PLANAR")
	if forma != "" && planar != "" {
		t.Setenv("FORMA_PLANAR", planar)
		return Tools{Forma: forma, Planar: planar, Home: root + "/l"}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeEnv, "1")
	return Tools{Forma: self, Home: root + "/l"}
}

// approved is the proposal as a step is given it.
func approved(t *testing.T, tools Tools, w, words string, r Reply) Approved {
	t.Helper()
	f, err := tools.Facts(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	return Approved{Folder: w, Digest: f.Digest(), Reply: r, Words: words, Limits: Limits{Max: 20}}
}

// listing is the projects with their repositories.
func listing(t *testing.T, tools Tools) []string {
	t.Helper()
	projects, err := tools.Projects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range projects {
		var repos []string
		for _, r := range p.Repositories {
			repos = append(repos, filepath.Base(r.Path))
		}
		slices.Sort(repos)
		out = append(out, p.Name+": "+strings.Join(repos, " "))
	}
	slices.Sort(out)
	return out
}

var whole = []string{"docs: docs", "engine: engine", "lib: lib", "shop: api web"}

func TestApplyingAPlan(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "shop, lib", proposal())
	got, err := tools.Apply(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Applied || len(got.Failed) != 0 || !slices.Equal(listing(t, tools), whole) {
		t.Fatalf("%+v\n%v", got, listing(t, tools))
	}
	if tools.Planar != "" && len(got.Notes) != 0 {
		t.Fatal(got.Notes) // every project is in planar's registry
	}
	// Each requirement is a committed note in the requiring project.
	projects, _ := tools.Projects(ctx)
	for _, p := range projects {
		notes := 0
		if p.Name == "shop" || p.Name == "engine" {
			notes = 1
		}
		files := strings.Fields(git(t, p.Folder, "ls-files", "graph/DROP-*/text.md"))
		if len(files) != notes || git(t, p.Folder, "status", "--porcelain") != "" {
			t.Fatalf("%s: %v %q", p.Name, files, git(t, p.Folder, "status", "--porcelain"))
		}
		if p.Name == "shop" {
			text, _ := os.ReadFile(filepath.Join(p.Folder, files[0]))
			// The command it names is one a person of lgs can type.
			if !strings.Contains(string(text), `read from "api/go.mod"`) || !strings.Contains(string(text), "'lgs forma link add <node> ") {
				t.Fatalf("%s", text)
			}
		}
	}
	// Asked again, nothing is made twice.
	again, err := tools.Apply(ctx, a)
	if err != nil || !again.Applied || again.Summary != got.Summary || !slices.Equal(listing(t, tools), whole) {
		t.Fatal(again, err)
	}
	// No repository was written.
	for _, r := range []string{"lib", "api", "web", "apps/engine", "docs"} {
		if s := git(t, filepath.Join(w, r), "status", "--porcelain", "--ignored"); s != "" {
			t.Fatalf("%s: %s", r, s)
		}
	}

	var ran [][]string
	codes := []int{1, 0}
	failed, err := tools.Extract(ctx, w, func(args []string) (int, error) {
		ran = append(ran, args)
		return codes[len(ran)-1], nil
	}, func(string, ...any) {})
	if err != nil || len(ran) != 2 || !slices.Equal(failed, []string{"shop"}) || ran[0][0] != "extract" {
		t.Fatal(ran, failed, err)
	}
	// What was started is not started again.
	if _, err := tools.Apply(ctx, a); err != nil {
		t.Fatal(err)
	}
	if record, _ := tools.Load(w); len(record.Extract) != 0 {
		t.Fatalf("%+v", record.Extract)
	}
}

func TestAProjectThatCannotBeMade(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	if tools.Planar != "" {
		t.Skip("the stand-in refuses; forma does not on request")
	}
	ctx := context.Background()
	t.Setenv("LGS_TEST_REFUSE", "api")
	got, err := tools.Apply(ctx, approved(t, tools, w, "all", proposal()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Failed) != 1 || got.Failed[0].Project != "shop" || !strings.Contains(got.Summary, "Not made") ||
		!slices.Equal(listing(t, tools), []string{"docs: docs", "engine: engine", "lib: lib", "shop: web"}) {
		t.Fatalf("%+v\n%v", got, listing(t, tools))
	}
	// The next run finds what is left and adds it to the project that was
	// begun, with no new proposal.
	t.Setenv("LGS_TEST_REFUSE", "")
	read, err := tools.read(ctx, w)
	if err != nil || read.Resume == nil {
		t.Fatal(read, err)
	}
	if p := read.Resume.Projects; len(p) != 1 || !p[0].Existing || p[0].Name != "shop" || !slices.Equal(p[0].Repositories, []string{"api"}) {
		t.Fatalf("%+v", p)
	}
	got, err = tools.Apply(ctx, approved(t, tools, w, "none", *read.Resume))
	if err != nil || len(got.Failed) != 0 || !slices.Equal(listing(t, tools), whole) {
		t.Fatal(got, err, listing(t, tools))
	}
}

func TestAnApplyCutShortIsFinished(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "all", proposal())
	f, _ := tools.Facts(ctx, w)
	plan, err := f.Plan(a.Reply)
	if err != nil {
		t.Fatal(err)
	}
	choice, _ := Select(plan, a.Words, a.Limits)
	record := Record{Folder: w, Asked: "x", Plan: plan, Choice: choice}
	// As a kill leaves it: the record, one project of one repository of two,
	// and another whose note is written and not committed.
	if err := tools.Save(record); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.make(ctx, Planned{Name: "shop", Members: plan.Projects[0].Members[:1]}, nil); err != nil {
		t.Fatal(err)
	}
	done, did, err := tools.Finish(ctx, w)
	if err != nil || !did || len(done.Result.Failed) != 0 || !slices.Equal(listing(t, tools), whole) || len(done.Extract) != 4 {
		t.Fatal(did, err, done.Result, listing(t, tools))
	}
	if _, did, err = tools.Finish(ctx, w); did || err != nil {
		t.Fatal(did, err)
	}
}

// Finishing a long plan lets the work of another folder in between.
func TestFinishingLetsOthersIn(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "none", proposal())
	f, _ := tools.Facts(ctx, w)
	plan, err := f.Plan(a.Reply)
	if err != nil {
		t.Fatal(err)
	}
	choice, _ := Select(plan, a.Words, a.Limits)
	if err := tools.Save(Record{Folder: w, Asked: "x", Plan: plan, Choice: choice}); err != nil {
		t.Fatal(err)
	}
	was := finishLasts
	t.Cleanup(func() { finishLasts = was })
	finishLasts = -time.Second

	saved, err := os.Stat(tools.file(w))
	if err != nil {
		t.Fatal(err)
	}
	between := make(chan bool, 1)
	go func() {
		// The other one waits for the lock while this holds it.
		for range 1000 {
			if now, err := os.Stat(tools.file(w)); err == nil && !now.ModTime().Equal(saved.ModTime()) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		err := tools.exclusive(ctx, func(context.Context) error {
			record, err := tools.Load(w)
			between <- err == nil && !record.Done
			return err
		})
		if err != nil {
			between <- false
		}
	}()
	done, did, err := tools.Finish(ctx, w)
	if err != nil || !did || !done.Done || !slices.Equal(listing(t, tools), whole) {
		t.Fatal(did, err, done.Result)
	}
	if !<-between {
		t.Error("the lock was held until the whole plan was carried out")
	}
}

// An apply that is cut short after it made a project leaves that project out of
// the next question. What was chosen for it stays chosen.
func TestAChoiceOutlivesAnApplyThatIsCutShort(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "all", proposal())
	was := stepLasts
	t.Cleanup(func() { stepLasts = was })
	stepLasts = -time.Second
	if got, err := tools.Apply(ctx, a); err != nil || !got.More {
		t.Fatal(got, err)
	}
	stepLasts = was
	read, err := tools.read(ctx, w)
	if err != nil || read.Resume == nil || len(read.Resume.Projects) != 3 {
		t.Fatal(read, err)
	}
	rest := approved(t, tools, w, "none", *read.Resume)
	reply, _ := json.Marshal(rest.Reply)
	checked, err := tools.check(ctx, Proposal{Folder: w, Digest: rest.Digest, Reply: reply, Limits: rest.Limits})
	if err != nil || !strings.Contains(checked.Question, `still chosen whatever you answer: "shop"`) {
		t.Fatal(checked.Question, checked.Refused, err)
	}
	if got, err := tools.Apply(ctx, rest); err != nil || !got.Applied || len(got.Failed) != 0 {
		t.Fatal(got, err)
	}
	record, err := tools.Load(w)
	if err != nil {
		t.Fatal(err)
	}
	var pending []string
	total := 0.0
	for _, e := range record.Extract {
		if e.State != Pending || e.ID == "" {
			t.Errorf("%+v", e)
		}
		pending = append(pending, e.Name)
		total += e.USD
	}
	slices.Sort(pending)
	if !slices.Equal(pending, []string{"docs", "engine", "lib", "shop"}) || total > 20 {
		t.Fatal(pending, total)
	}
}

// A chosen project that could not be made stays chosen under a later answer,
// and is extracted once it is made.
func TestAChoiceOfAProjectThatFailedStays(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	// Only the stand-in refuses a repository on request.
	t.Setenv("LGS_E2E_FORMA", "")
	tools := testTools(t, root)
	ctx := context.Background()
	t.Setenv("LGS_TEST_REFUSE", "lib")
	if _, err := tools.Apply(ctx, approved(t, tools, w, "lib", proposal())); err != nil {
		t.Fatal(err)
	}
	var ran []string
	run := func(args []string) (int, error) {
		ran = append(ran, args[len(args)-1])
		return 0, nil
	}
	extract := func() {
		t.Helper()
		if _, err := tools.Extract(ctx, w, run, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
	}
	extract()
	if len(ran) != 0 {
		t.Fatal("a project that was not made was extracted", ran)
	}
	t.Setenv("LGS_TEST_REFUSE", "")
	read, err := tools.read(ctx, w)
	if err != nil || read.Resume == nil {
		t.Fatal(read, err)
	}
	if _, err := tools.Apply(ctx, approved(t, tools, w, "none", *read.Resume)); err != nil {
		t.Fatal(err)
	}
	extract()
	if !slices.Equal(ran, []string{"PRJ-lib"}) {
		t.Fatal(ran)
	}
}

func TestAPlanThatTakesLongerThanAStepIsCarriedOutOverSeveral(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "none", proposal())
	was := stepLasts
	t.Cleanup(func() { stepLasts = was })
	stepLasts = -time.Second
	got, err := tools.Apply(ctx, a)
	if err != nil || !got.Applied || !got.More || got.Count != 1 || got.Of != 4 || len(listing(t, tools)) != 1 {
		t.Fatal(got, err)
	}
	stepLasts = was
	if got, err = tools.Apply(ctx, a); err != nil || got.More || !slices.Equal(listing(t, tools), whole) {
		t.Fatal(got, err, listing(t, tools))
	}
}

// A step shorter than looking at all the notes still comes to an end: what one
// step tried, a note or a project that is refused, the next does not try
// again.
func TestNotesThatOutlastAStepAreEachTriedOnce(t *testing.T) {
	for _, refused := range []bool{false, true} {
		root := scratch(t)
		w := folder(t, root)
		if refused {
			// Only the stand-in refuses on request.
			t.Setenv("LGS_E2E_FORMA", "")
		}
		tools := testTools(t, root)
		if refused {
			t.Setenv("LGS_TEST_REFUSE", "docs")
			t.Setenv("LGS_TEST_REFUSE_DROP", "requires-lib")
		}
		ctx := context.Background()
		a := approved(t, tools, w, "none", proposal())
		was := stepLasts
		t.Cleanup(func() { stepLasts = was })
		stepLasts = -time.Second
		var got Apply
		var noted []int
		for call := 0; call == 0 || got.More; call++ {
			if call == 10 {
				t.Fatalf("no end: %+v", got)
			}
			var err error
			if got, err = tools.Apply(ctx, a); err != nil || !got.Applied {
				t.Fatal(got, err)
			}
			if got.More && got.Noted > 0 {
				noted = append(noted, got.Noted)
			}
		}
		stepLasts = was
		if len(noted) == 0 || !slices.IsSorted(noted) {
			t.Fatal(noted)
		}
		record, err := tools.Load(w)
		if err != nil || len(record.Noted) != 0 || len(record.Refused) != 0 || record.Done == refused {
			t.Fatal(record, err)
		}
		if !refused {
			if len(got.Failed) != 0 || strings.Contains(got.Summary, "Not kept") || !slices.Equal(listing(t, tools), whole) {
				t.Fatalf("%+v", got)
			}
			continue
		}
		if len(got.Failed) != 1 || !strings.Contains(got.Summary, "Not kept") {
			t.Fatalf("%+v", got)
		}
		// Finishing tries again what was refused.
		t.Setenv("LGS_TEST_REFUSE", "")
		t.Setenv("LGS_TEST_REFUSE_DROP", "")
		done, _, err := tools.Finish(ctx, w)
		if err != nil || !done.Done || len(done.Result.Failed) != 0 || !slices.Equal(listing(t, tools), whole) {
			t.Fatal(done.Result, err)
		}
	}
}

func TestStepsAnswerInJSON(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	step := func(name string, in any, into any) {
		t.Helper()
		data, _ := json.Marshal(in)
		var out strings.Builder
		if err := tools.Step(context.Background(), name, strings.NewReader(string(data)), &out); err != nil {
			t.Fatal(name, err)
		}
		if err := json.Unmarshal([]byte(out.String()), into); err != nil {
			t.Fatal(name, err)
		}
	}
	var got ReadAnswer
	step("onboard-read", map[string]any{"folder": w}, &got)
	if got.Digest == "" || !strings.Contains(got.Task, `"declared_dependencies"`) || got.Resume != nil || got.Nothing != "" {
		t.Fatalf("%+v", got)
	}
	reply, _ := json.Marshal(proposal())
	x := map[string]any{"folder": w, "digest": got.Digest, "reply": json.RawMessage(reply), "max_cost_usd": 20, "spent_usd": 0.1}
	var checked Checked
	step("onboard-check", x, &checked)
	if !checked.OK || len(checked.Pages) != 1 || !strings.Contains(checked.Question, "all, none") {
		t.Fatalf("%+v", checked)
	}
	var selected Selected
	x["words"] = "nothing like it"
	step("onboard-select", x, &selected)
	if selected.OK || selected.Refused == "" {
		t.Fatalf("%+v", selected)
	}
	x["words"] = "lib"
	step("onboard-select", x, &selected)
	if !selected.OK || !slices.Equal(selected.Names, []string{"lib"}) || selected.USD["lib"] <= 0 {
		t.Fatalf("%+v", selected)
	}
	x["reply"] = json.RawMessage(`{"projects":[]}`)
	step("onboard-check", x, &checked)
	if checked.OK || !strings.Contains(checked.Refused, "in no project") {
		t.Fatalf("%+v", checked)
	}
	x["digest"] = "old"
	step("onboard-check", x, &checked)
	if !checked.Stale {
		t.Fatalf("%+v", checked)
	}
	var applied Apply
	step("onboard-apply", x, &applied)
	if applied.Applied || applied.Why == "" || len(listing(t, tools)) != 0 {
		t.Fatalf("%+v", applied)
	}
	if err := tools.Step(context.Background(), "onboard-else", strings.NewReader("{}"), io.Discard); err == nil {
		t.Fatal("no refusal")
	}
}

// A project that was removed since is made again when the same proposal is
// approved again, and each time a plan is carried out whole is counted, so
// that 'lgs .' knows to look for extractions.
func TestTheSameApprovalAgainMakesWhatIsGone(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	// Only the stand-in keeps its projects in a file that can be emptied.
	t.Setenv("LGS_E2E_FORMA", "")
	tools := testTools(t, root)
	ctx := context.Background()
	a := approved(t, tools, w, "none", proposal())
	if _, err := tools.Apply(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(os.Getenv("FORMA_HOME")); err != nil {
		t.Fatal(err)
	}
	got, err := tools.Apply(ctx, a)
	if err != nil || !got.Applied || !slices.Equal(listing(t, tools), whole) {
		t.Fatal(got, err, listing(t, tools))
	}
	record, err := tools.Load(w)
	if err != nil || record.Applied != 2 {
		t.Fatal(record.Applied, err)
	}
}

// An extraction that was started for one plan is started again when a later
// plan chooses it again, and one that is left out is said.
func TestAnExtractionChosenAgainIsNotDropped(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	quiet := func(string, ...any) {}
	started := func() {
		t.Helper()
		if _, err := tools.Extract(ctx, w, func([]string) (int, error) { return 1, nil }, quiet); err != nil {
			t.Fatal(err)
		}
	}
	first := approved(t, tools, w, "lib", proposal())
	if _, err := tools.Apply(ctx, first); err != nil {
		t.Fatal(err)
	}
	started()
	got, err := tools.Apply(ctx, first)
	if err != nil || !strings.Contains(got.Summary, `"lib" was started for this plan and is not started again; to run it: lgs forma extract`) {
		t.Fatal(got.Summary, err)
	}
	repo(t, w+"/lib-ui", nil)
	next := Reply{Projects: []Proposed{{Name: "lib", Existing: true, Repositories: []string{"lib-ui"}}}}
	if _, err := tools.Apply(ctx, approved(t, tools, w, "lib", next)); err != nil {
		t.Fatal(err)
	}
	record, err := tools.Load(w)
	if err != nil || len(record.Extract) != 1 || record.Extract[0].Name != "lib" || record.Extract[0].State != Pending {
		t.Fatal(record.Extract, err)
	}
}

// A plan approved while an extraction runs chooses it again: the end of the
// one that runs does not take the new choice off.
func TestAChoiceMadeWhileItRunsStays(t *testing.T) {
	root := scratch(t)
	tools := Tools{Home: root}
	ctx := context.Background()
	record := Record{Folder: root, Extract: []Extraction{{ID: "PRJ-a", Name: "a", USD: 1, State: Pending}}}
	if err := tools.Save(record); err != nil {
		t.Fatal(err)
	}
	var runs int
	_, err := tools.Extract(ctx, root, func([]string) (int, error) {
		if runs++; runs == 1 {
			return 0, tools.Save(record)
		}
		return 0, nil
	}, func(string, ...any) {})
	if err != nil || runs != 2 {
		t.Fatal(runs, err)
	}
}

// What an earlier plan chose and has not started counts against the limit of
// the next one.
func TestPendingExtractionsStayWithinTheLimit(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	total := func() (sum float64) {
		record, err := tools.Load(w)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range record.Extract {
			sum += e.USD
		}
		return sum
	}
	if _, err := tools.Apply(ctx, approved(t, tools, w, "lib, shop", proposal())); err != nil {
		t.Fatal(err)
	}
	repo(t, w+"/lib-ui", nil)
	next := approved(t, tools, w, "lib", Reply{Projects: []Proposed{{Name: "lib", Existing: true, Repositories: []string{"lib-ui"}}}})
	next.Limits = Limits{Max: 2, Spent: 0.5}
	got, err := tools.Apply(ctx, next)
	if err != nil || total() > 1.5 || total() < 1.4 || !strings.Contains(got.Summary, "at most 1.50 USD") {
		t.Fatal(total(), got.Summary, got.Why, err)
	}
	said, err := tools.Cap(ctx, w, 0.5)
	if err != nil || total() > 0.5 || len(said) == 0 {
		t.Fatal(total(), said, err)
	}
	// Carried out again, the plan keeps the lower limit.
	if _, err := tools.Apply(ctx, next); err != nil || total() > 0.5 {
		t.Fatal(total(), err)
	}
}

// A GIT_DIR of the person's shell names no repository of theirs to the commit
// that keeps a requirement.
func TestAnInheritedGitDirIsNotWritten(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	a := approved(t, tools, w, "none", proposal())
	before := git(t, w+"/docs", "log", "--format=%s")
	t.Setenv("GIT_DIR", w+"/docs/.git")
	got, err := tools.Apply(context.Background(), a)
	os.Unsetenv("GIT_DIR")
	if err != nil || strings.Contains(got.Summary, "Not kept") {
		t.Fatal(got.Summary, err)
	}
	if after := git(t, w+"/docs", "log", "--format=%s"); after != before || git(t, w+"/docs", "status", "--porcelain") != "" {
		t.Fatal("a repository was written:", after)
	}
}

// Forma takes no dot in a drop's name: a required project with one is kept all
// the same, and apart from the project written with a hyphen.
func TestARequiredProjectWithADot(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	r := proposal()
	r.Projects[1].Name, r.Projects[3].Name = "core.js", "core-js"
	r.Requires = []Judged{{From: "engine", To: "core.js", Why: "x"}, {From: "engine", To: "core-js", Why: "y"}}
	got, err := tools.Apply(ctx, approved(t, tools, w, "none", r))
	if err != nil || strings.Contains(got.Summary, "Not kept") {
		t.Fatal(got.Summary, err)
	}
	projects, _ := tools.Projects(ctx)
	i := slices.IndexFunc(projects, func(p Project) bool { return p.Name == "engine" })
	if files := strings.Fields(git(t, projects[i].Folder, "ls-files", "graph/DROP-*/text.md")); len(files) != 2 {
		t.Fatal(files)
	}
}

// The person's excludes do not keep a note from being committed.
func TestANoteThatGitIgnoresIsCommitted(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	write(t, root+"/ignore", "*.md\ngraph/\n")
	write(t, root+"/gitconfig", "[core]\n\texcludesFile = "+root+"/ignore\n")
	got, err := tools.Apply(ctx, approved(t, tools, w, "none", proposal()))
	if err != nil || strings.Contains(got.Summary, "Not kept") {
		t.Fatal(got.Summary, err)
	}
	projects, _ := tools.Projects(ctx)
	i := slices.IndexFunc(projects, func(p Project) bool { return p.Name == "shop" })
	if files := git(t, projects[i].Folder, "ls-tree", "-r", "--name-only", "HEAD"); !strings.Contains(files, "/text.md") {
		t.Fatalf("not committed: %q", files)
	}
}

// A stop that arrives while a command fails is obeyed there, also when nothing
// comes after it.
// After a step is killed, what it left running may still make a project and
// holds the lock: a folder with a plan that is not finished is read after it.
func TestAReadWaitsForWhatStillChangesProjects(t *testing.T) {
	root := scratch(t)
	w := folder(t, root)
	tools := testTools(t, root)
	ctx := context.Background()
	held, release := make(chan struct{}), make(chan struct{})
	ended := make(chan error, 1)
	hold := func() {
		t.Helper()
		go func() {
			ended <- tools.exclusive(ctx, func(context.Context) error {
				held <- struct{}{}
				<-release
				return nil
			})
		}()
		<-held
	}
	free := func() {
		t.Helper()
		release <- struct{}{}
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}

	// With no plan that is not finished, nothing is waited for.
	hold()
	if got, err := tools.read(ctx, w); err != nil || got.Digest == "" {
		t.Fatal(got, err)
	}
	free()

	a := approved(t, tools, w, "none", proposal())
	was := stepLasts
	t.Cleanup(func() { stepLasts = was })
	stepLasts = -time.Second
	if got, err := tools.Apply(ctx, a); err != nil || !got.More {
		t.Fatal(got, err)
	}
	stepLasts = was
	record, err := tools.Load(w)
	if err != nil {
		t.Fatal(err)
	}

	hold()
	answered := make(chan ReadAnswer, 1)
	go func() {
		got, err := tools.read(ctx, w)
		if err != nil {
			t.Error(err)
		}
		answered <- got
	}()
	select {
	case got := <-answered:
		t.Fatal("read while a change was made", got)
	case <-time.After(500 * time.Millisecond):
	}
	// What was left running makes the rest, and ends.
	if _, _, err := tools.carry(ctx, &record, time.Time{}); err != nil {
		t.Fatal(err)
	}
	record.Done = false
	if err := tools.Save(record); err != nil {
		t.Fatal(err)
	}
	free()
	if got := <-answered; got.Nothing == "" {
		t.Fatal("read before the change ended", got)
	}

	// The wait ends with a stop, and at its limit.
	hold()
	defer free()
	stopped, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if _, err := tools.read(stopped, w); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	waits := readWaits
	t.Cleanup(func() { readWaits = waits })
	readWaits = 200 * time.Millisecond
	if _, err := tools.read(ctx, w); err == nil || !strings.Contains(err.Error(), "has not ended") {
		t.Fatal(err)
	}
}

// The process of a step that waits is ended by a stop sent to it.
func TestAStopEndsAReadThatWaits(t *testing.T) {
	const env = "LGS_TEST_WAIT"
	if file := os.Getenv(env); file != "" {
		os.Stdout.WriteString("waits\n")
		t.Fatal(tool.WaitFree(context.Background(), file, 20*time.Second))
	}
	file := filepath.Join(t.TempDir(), "apply.lock")
	err := tool.Exclusive(context.Background(), file, func(context.Context) error {
		cmd := exec.Command(os.Args[0], "-test.run=^TestAStopEndsAReadThatWaits$")
		cmd.Env = append(os.Environ(), env+"="+file)
		out, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
		// The process this test started.
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			return err
		}
		var exit *exec.ExitError
		if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
			t.Error("the stop did not end it:", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAStopWhileACommandFails(t *testing.T) {
	for _, at := range []struct {
		name string
		made []string
	}{{"api", []string{"shop: web"}}, {"requires-lib", whole}} {
		t.Run(at.name, func(t *testing.T) {
			t.Setenv("LGS_E2E_FORMA", "") // the stand-in sends the stop
			root := scratch(t)
			w := folder(t, root)
			tools := testTools(t, root)
			t.Setenv("LGS_TEST_STOP", at.name)
			_, err := tools.Apply(context.Background(), approved(t, tools, w, "none", proposal()))
			if err == nil || !strings.Contains(err.Error(), "it was stopped") {
				t.Fatal(err)
			}
			record, err := tools.Load(w)
			if err != nil || record.Done || len(record.Refused) != 0 {
				t.Fatal(err, record.Done, record.Refused)
			}
			for _, why := range record.Noted {
				if why != "" {
					t.Error("recorded as refused:", why)
				}
			}
			if got := listing(t, tools); !slices.Equal(got, at.made) {
				t.Error(got)
			}
		})
	}
}
