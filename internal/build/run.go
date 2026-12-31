package build

// Step is what the workflows call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// maxStepInput is what centurion.check@1 gives a command on stdin.
const maxStepInput = 1 << 20

// stepInput is what a step is given on its standard input.
type stepInput struct {
	Project string  `json:"project"`
	Node    string  `json:"node"`
	MaxUSD  float64 `json:"max_cost_usd"`
	Unit    string  `json:"unit"`
	Graph   string  `json:"graph"`
	Branch  string  `json:"branch"`
	Base    string  `json:"base"`  // the commit the work starts from
	Tree    string  `json:"tree"`  // the tree that build-take gave
	Fresh   bool    `json:"fresh"` // of prepare: drop what was written
	Judge   bool    `json:"judge"` // of look: what the judge is given, not the builder
	// Of rehearse: the plan to rehearse.
	Plan string `json:"plan"` // the answer of build-plan, as it was
	// Of look.
	Open     []string `json:"open"`
	Failures string   `json:"failures"`
	// Of write.
	Write  []Write  `json:"write"`
	Delete []string `json:"delete"`
	// Of record: what failed or was skipped, and the units whose commands run
	// again, all when nil.
	Results []Outcome `json:"results"`
	Only    []string  `json:"only"`
	// Of the review: what it reads, what was asked for, whether the turn is the
	// last, and what the reviewer found.
	Scope    []Span    `json:"scope"`
	Read     []ref     `json:"read"`
	Last     bool      `json:"last"`
	Findings []Finding `json:"findings"`
	Unopened []ref     `json:"unopened"` // asked for by a last turn, and not given
	// Of settle: the findings were sorted, and what the second looks answered.
	Sorted bool     `json:"sorted"`
	Looks  []second `json:"looks"`
	// Of steer: what the review says waits in Forma.
	Waits []string `json:"waits"`
	// Of the draft steps: what a model drafted.
	Draft links.Draft `json:"draft"`
	// Of plan: the recorded review of the branches as they are.
	Recorded *Recorded `json:"recorded"`
	// Of record: the judged evals of units that were checked after a patch.
	Rejudged []rejudged `json:"rejudged"`
	// Of review-look and review-settle: what the review before this one kept.
	Prior *Recorded `json:"prior"`
	// Of review-settle: that no reviewer read anything, and the IDs the reviewer
	// says are gone.
	Again bool     `json:"again"`
	Gone  []string `json:"gone"`
	// Of plan and review-settle: what recorded runs of the unit workflow, and this
	// run's, did to units.
	Did []Did `json:"did"`
	// Of look, of a patch: whether it is one, and the files of the unit.
	Patch bool `json:"patch"`
	// Of prepare and commit: the unit's commit, when the work is on a unit that
	// is built.
	Was string `json:"was"`
	// The profiles the run was started with, by repository, as a JSON text: the
	// workflows pass it on as it is.
	Profiles string `json:"profiles"`
	// The step holds a slot of the pool of heavy work.
	Held bool `json:"held"`
	// Of the steps of commands. Split is that the workflow runs them itself; a
	// run of an earlier version leaves it out, and the step runs them.
	Split     bool      `json:"split"`
	Eval      string    `json:"eval"`      // of copy
	Commit    string    `json:"commit"`    // of copy: what to check, when it is made
	Dir       string    `json:"dir"`       // of remove
	Ran       []ranEval `json:"ran"`       // of results, and of record
	Rechecked bool      `json:"rechecked"` // of commit
	// Of plan: the programs the run was started with.
	Programs []string `json:"programs"`
	Path     string   `json:"path"` // where a bare name among them was found
	// The commits whose results the last step of the build recorded.
	RecordedTips map[string]string `json:"recorded_tips"`
	// Of settle and commit.
	outcomes
}

var (
	buildBranch = regexp.MustCompile("^" + BranchPrefix + "[1-9][0-9]*$")
	objectName  = regexp.MustCompile("^([0-9a-f]{40}|[0-9a-f]{64})$")
)

// plainName reports whether a name of forma's can be a file's.
func plainName(name string) bool {
	return name != "" && tool.Plain(name) && filepath.IsLocal(name) && !strings.ContainsAny(name, `/\`)
}

// signals is ctx, which ends when this process is asked to stop.
func signals(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// Step runs one step of a run: it reads a JSON object from in and writes one
// to out. The workflows legatus/build, legatus/build-unit and legatus/review
// are the callers.
func (t Tools) Step(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, maxStepInput))
	if err != nil {
		return err
	}
	x := &step{t: t, ctx: ctx}
	if err := json.Unmarshal(data, &x.in); err != nil {
		return err
	}
	answer, err := x.run(name)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	// A turn's task holds code: escaped for HTML it would be several times larger.
	enc.SetEscapeHTML(false)
	return enc.Encode(answer)
}

// needs is what each step must be given, beside the project.
var needs = map[string][]string{
	"build-plan":    nil,
	"build-unit":    {"unit", "graph"},
	"build-prepare": {"unit", "graph", "branch", "base"},
	"build-look":    {"unit", "graph", "branch"},
	"build-write":   {"unit", "graph", "branch"},
	"build-take":    {"unit", "graph", "branch"},
	"build-check":   {"unit", "graph", "branch", "base", "tree"},
	"build-settle":  {"unit", "graph"},
	"build-commit":  {"unit", "graph", "branch", "base", "tree"},
	"build-record":  {"graph", "branch"},
	"build-clean":   {"branch"},
	"build-gives":   {"unit", "graph", "base"},
	"build-copy":    {"unit", "graph", "branch"},
	"build-results": nil,
	"build-remove":  {"branch"},
	"build-say":     nil,
	"build-steer":   {"graph"},
	"build-answers": nil,
	"build-draft":   nil,
	"build-follow":  nil,
	"review-scope":  {"graph"},
	"review-sort":   {"graph"},
	"review-check":  {"graph"},
	"review-look":   {"graph"},
	"review-settle": {"graph"},
}

func (x *step) given(name string) error {
	if name == "build-rehearse" {
		return nil
	}
	wants, known := needs[name]
	if !known {
		return fmt.Errorf("there is no step %q", name)
	}
	values := map[string]string{"project": x.in.Project, "unit": x.in.Unit, "graph": x.in.Graph,
		"branch": x.in.Branch, "base": x.in.Base, "tree": x.in.Tree}
	for _, value := range append([]string{"project"}, wants...) {
		if values[value] == "" {
			return fmt.Errorf("the step %s was given no %s", name, value)
		}
	}
	return nil
}

func (x *step) run(name string) (any, error) {
	if err := x.given(name); err != nil {
		return nil, err
	}
	answer, err := x.dispatch(name)
	if errors.Is(err, errNeedsSlot) {
		return map[string]any{"needs_slot": true}, nil
	}
	if errors.Is(err, errChanged) {
		return stepRefusal{"graph-changed", err.Error()}, nil
	}
	return answer, err
}

func (x *step) dispatch(name string) (any, error) {
	switch {
	case x.in.Branch != "" && !buildBranch.MatchString(x.in.Branch):
		return nil, fmt.Errorf("a build's branch is %s<number>, not %q", BranchPrefix, x.in.Branch)
	case x.in.Base != "" && !objectName.MatchString(x.in.Base), x.in.Tree != "" && !objectName.MatchString(x.in.Tree),
		x.in.Was != "" && !objectName.MatchString(x.in.Was):
		return nil, errors.New("base and tree are full object names")
	}
	switch name {
	case "build-plan":
		return x.plan()
	case "build-say":
		return map[string]any{"why": said(x.in.Failures)}, nil
	case "build-rehearse":
		return x.t.rehearse(x.ctx, x.in), nil
	case "build-clean":
		// Also for a design that is refused by now.
		if !plainName(x.in.Project) {
			return nil, fmt.Errorf("%q is no project's ID", x.in.Project)
		}
		x.u.Project.ID = x.in.Project
		return x.clean()
	case "build-results":
		return map[string]any{"results": results(x.in.Ran)}, nil
	case "build-remove":
		if !plainName(x.in.Project) {
			return nil, fmt.Errorf("%q is no project's ID", x.in.Project)
		}
		x.u.Project.ID = x.in.Project
		return x.remove()
	case "review-scope":
		return x.reviewScope()
	case "review-look":
		return x.reviewLook()
	case "review-sort":
		return x.reviewSort()
	case "review-check":
		return x.reviewCheck()
	case "review-settle":
		return x.reviewSettle()
	case "build-answers":
		return x.answers()
	case "build-draft", "build-follow":
		return x.draft(name == "build-follow")
	}
	spec := ""
	if name == "build-look" || name == "build-gives" {
		spec = x.in.Unit
	}
	refused, err := x.load("", spec)
	switch {
	case err != nil:
		return nil, err
	case refused != nil:
		return refused, nil
	case x.in.Graph != x.u.Graph:
		return stepRefusal{"graph-changed", "the design changed since the build was planned"}, nil
	case name == "build-record":
		return x.record()
	case name == "build-steer":
		return x.steer()
	}
	u := x.find(x.in.Unit)
	if u.ID == "" {
		return nil, fmt.Errorf("the design has no unit %q", x.in.Unit)
	}
	switch name {
	case "build-unit", "build-look", "build-take", "build-check", "build-copy", "build-settle", "build-commit":
		// Which accept lines can be run depends on what is built by now.
		if u.Evals, err = x.evals(u); err != nil {
			return nil, err
		}
	}
	switch name {
	case "build-unit":
		// The repository says which profile a copy of the unit is given.
		return map[string]any{"unit": u.Unit, "repository": u.Repository, "evals": u.Evals}, nil
	case "build-settle":
		return x.settle(u)
	}
	repo, no := x.repo(u.Repository)
	if no != nil {
		return no, nil
	}
	switch name {
	case "build-prepare":
		return x.prepare(u, repo)
	case "build-look":
		return x.look(u, repo)
	case "build-write":
		return x.write(u, repo)
	case "build-take":
		return x.take(u, repo)
	case "build-check":
		return x.check(u, repo)
	case "build-copy":
		return x.copyOf(u, repo)
	case "build-commit":
		return x.commit(u, repo)
	case "build-gives":
		return x.gives(u, repo)
	}
	return nil, fmt.Errorf("there is no step %q", name)
}
