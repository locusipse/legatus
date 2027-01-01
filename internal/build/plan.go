package build

// What a build would do: the units in their order, the repositories and the
// branch, the commands that will run, what it is estimated to cost, and how
// the run takes the units. Planning writes nothing.

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// The limit on what the models of one build may cost, in USD.
const (
	DefaultUSD = 10.0
	MostUSD    = 50.0
	LeastUSD   = 0.05
)

const (
	// The most of the gate's summary: Centurion cuts a gate's text off at 16 KB,
	// and the rehearsal and the cost follow the summary.
	maxPlanSummary = 14000
	// maxNamed is how many accept lines that are not run the gate names, of
	// each reason.
	maxNamed = 5
)

// A run owns at most 64 child runs, so a design of more units than
// childLimit is built several units to a child run. groupLimit is for a test of
// that with a small design, set when the program is built.
var (
	groupLimit string
	childLimit = func() int {
		if n, err := strconv.Atoi(groupLimit); err == nil && n > 0 && n < mostChildren {
			return n
		}
		return mostChildren
	}()
)

// The rest of a run's child runs are for its reviews and the rounds of fixing.
const mostChildren = 48

type planRepository struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Base string `json:"base"`           // the commit the branch starts from
	From string `json:"from,omitempty"` // the build branch that commit is of
	Left string `json:"left,omitempty"` // a build branch that is not merged and not gone on from
}

// planUnit is a unit as the run is told it.
type planUnit struct {
	Unit       string   `json:"unit"`
	Repository string   `json:"repository"`
	Base       string   `json:"base"`
	Waits      []string `json:"waits"` // of the units this build builds
	Evals      []string `json:"evals"`
}

// Planned is what build-plan answers.
type Planned struct {
	Refused string `json:"refused,omitempty"`
	Why     string `json:"why,omitempty"`
	Nothing bool   `json:"nothing,omitempty"`
	// Summary and Cost are the gate's text, before and after what the rehearsal
	// says.
	Summary      string           `json:"summary,omitempty"`
	Cost         string           `json:"cost,omitempty"`
	Graph        string           `json:"graph,omitempty"`
	Branch       string           `json:"branch,omitempty"`
	Repositories []planRepository `json:"repositories,omitempty"`
	// Stages are built one after another, and the batches of a stage at the
	// same time. A batch is one child run, which builds its units in order.
	Stages [][][]planUnit `json:"stages,omitempty"`
	// The units whose commands the question lists: the only ones whose commands
	// the build runs again at the end.
	Only []string `json:"only,omitempty"`
	// The review that follows; ReviewOnly is that nothing is built before it.
	Review     *planReview `json:"review,omitempty"`
	ReviewOnly bool        `json:"review_only,omitempty"`
	// The units that require one whose patch was not followed up, and that one,
	// in waves: what the run does before anything is reviewed.
	Pending [][]fixUnit `json:"pending,omitempty"`
	// The commit of each repository that a review alone would read.
	Tips map[string]string `json:"tips,omitempty"`
	// The commit a build's branch starts from where a repository has none yet:
	// that of every repository a fix may be committed to.
	Bases map[string]string `json:"bases,omitempty"`
}

func (x *step) bases() map[string]string {
	out := map[string]string{}
	for _, r := range x.u.Repositories {
		if r.Base != "" {
			out[r.Name] = r.Base
		}
	}
	return out
}

// roundSaid is what the question says of fixing, with the typical cost of one
// round.
func roundSaid(patch, review float64) string {
	return fmt.Sprintf("Blocking findings on a unit's code are patched and reviewed again: at most %d rounds. "+
		"A round is typically %.2f USD.", fixRounds, patch+review)
}

// neverReady says why a review of this plan cannot end in ready, or "".
func (x *step) neverReady(unmerged []Span, notAgain int) (string, error) {
	why, err := (&reviewing{ctx: x.ctx, a: x.u, spans: unmerged}).standing()
	if err != nil {
		return "", err
	}
	if notAgain > 0 {
		why = append(why, fmt.Sprintf("the evals of %s outside the node are not run", count(notAgain, "unit")))
	}
	if len(why) == 0 {
		return "", nil
	}
	return " The review cannot end in ready: " + strings.Join(why, "; ") + ".", nil
}

func refusal(kind, why string) (any, error) { return Planned{Refused: kind, Why: why}, nil }

// owes is what the branches owe after the review the run was given.
func (x *step) owes(unmerged []Span) (Owed, error) {
	prior := x.in.Prior
	if x.in.Recorded != nil {
		prior = x.in.Recorded
	}
	asked, err := x.t.links().Decided(x.ctx, x.u.project())
	if err != nil {
		return Owed{}, err
	}
	return x.u.Owes(x.ctx, prior, unmerged, x.in.Did, asked)
}

// plan says what a build would do.
func (x *step) plan() (any, error) {
	refused, err := x.load(x.in.Node, "")
	switch {
	case err != nil:
		return nil, err
	case refused != nil:
		return refusal(refused.Refused, refused.Why)
	}
	// Before what a half made change lacks is said: its advice may write over
	// what the person has edited since.
	if err := x.t.HalfMade(x.ctx, x.u.project()); err != nil {
		return refusal("uncommitted", tool.Line(err.Error(), 2*maxText))
	}
	g, err := x.t.Green(x.ctx, x.u.Project.Folder, x.in.Node)
	switch {
	case err != nil:
		return nil, err
	case !g.Green:
		return refusal("green", g.NotGreen(x.in.Node, x.u.Project.Name))
	case g.Graph != x.u.Graph:
		return refusal("graph-changed", "the design changed while it was read: run lgs build again")
	case !x.u.Committed:
		return refusal("uncommitted", Uncommitted(x.u.Project.Folder))
	}

	switch why, err := x.stale(); {
	case err != nil:
		return nil, err
	case why != "":
		return refusal("profile", why)
	}

	// Only the units to build and those they wait on can refuse the build.
	kind, why, in, err := x.u.Ready(x.ctx, x.in.MaxUSD)
	switch {
	case err != nil:
		return nil, err
	case kind != "":
		return refusal(kind, why)
	}
	var todo, again []*Unit
	var done []string
	reasons := map[string]string{}
	for _, u := range x.all {
		selected := slices.Contains(x.u.Selected, u.Unit)
		if u.Built.Holds() {
			// What was built before, anywhere in the project, is checked again at
			// the end.
			if _, no := x.repo(u.Repository); no == nil {
				again = append(again, u)
			}
			if selected {
				done = append(done, u.Unit)
			}
			continue
		}
		if !selected {
			continue
		}
		switch u.Built.State {
		case stateUndone:
			reasons[u.Unit] = "its code was removed or reverted"
		case stateChanged:
			reasons[u.Unit] = "changed"
		default:
			reasons[u.Unit] = "never built"
		}
		todo = append(todo, u)
	}

	// A number no repository has: the branch of this name is this build's alone.
	last := 0
	for _, r := range x.u.Repositories {
		last = max(last, r.Last)
	}
	var repositories []planRepository
	for _, r := range in {
		repositories = append(repositories, planRepository{r.Name, r.Path, r.Base, r.From, r.Left})
	}
	branch := BranchPrefix + strconv.Itoa(last+1)

	// What is already on a build's branch, which the review reads with what this
	// build adds.
	unmerged, err := x.u.Unmerged(x.ctx)
	if err != nil {
		return nil, err
	}
	standing, err := onBranch(x.ctx, x.u.Repositories, x.all, unmerged)
	if err != nil {
		return nil, err
	}
	if len(todo) == 0 {
		if len(standing) == 0 {
			summary := nothingToBuild(len(done))
			if len(unmerged) > 0 {
				summary += " " + NoUnit(unmerged)
			}
			return Planned{Nothing: true, Summary: summary}, nil
		}
		return x.reviewOnly(len(done), unmerged, standing, again, branch)
	}
	Order(todo)
	waves := Waves(todo)
	// What says how often a command runs, and what no build checks, is left
	// out where the question has no room for it: it refuses no build.
	brief := false
	ask := func(again []*Unit, notAgain int) string {
		summary := x.summary(waves, again, notAgain, reasons, repositories, branch, done, brief)
		if len(summary) > maxPlanSummary && !brief {
			brief = true
			summary = x.summary(waves, again, notAgain, reasons, repositories, branch, done, brief)
		}
		return summary
	}
	summary := ask(again, 0)
	notAgain := 0
	if len(summary) > maxPlanSummary && x.in.Node != "" {
		// A part is shorter only when the rest is not run again.
		part := slices.DeleteFunc(slices.Clone(again), func(u *Unit) bool { return !slices.Contains(x.u.Selected, u.Unit) })
		notAgain = len(again) - len(part)
		brief = false
		summary = ask(part, notAgain)
		again = part
	}
	if len(summary) > maxPlanSummary {
		return refusal("too-large", "the question cannot show every command and unit of this build: name a smaller node, as in 'lgs build <node>'")
	}
	var only []string
	for _, u := range slices.Concat(todo, again) {
		only = append(only, u.Unit)
	}
	estimate, review, err := x.estimate(todo, unmerged, standing)
	if err != nil {
		return nil, err
	}
	limit := x.in.MaxUSD
	cost := fmt.Sprintf("The models are estimated to cost %.2f USD, the review included, and may cost at most %.2f USD in all: "+
		"a unit is tried 3 times at most, and one turn costs at most 1 USD. %s", estimate+review, limit, howEstimated)
	most := min(reviewMostUSD, limit)
	cost += fmt.Sprintf(" The review: typically %.2f USD, at most %.2f; %.2f USD is held back for it.", review, most, reviewHoldUSD)
	patch := estimate / float64(len(todo))
	cost += " " + roundSaid(patch, review)
	never, err := x.neverReady(unmerged, notAgain)
	if err != nil {
		return nil, err
	}
	cost += never
	if left := limit - reviewHoldUSD; estimate > left+1e-9 {
		cost += fmt.Sprintf(" The units are estimated to cost more than the %.2f USD left for them: those the money does not reach "+
			"are built by the next lgs build.", left)
	}
	owed, err := x.owes(unmerged)
	if err != nil {
		return nil, err
	}
	pending := x.pending(owed)
	switch why, err := x.unprofiled(); {
	case err != nil:
		return nil, err
	case why != "":
		return refusal("unprofiled", why)
	}
	cost += followUp(pending) + triedBefore(owed.ToPatch())
	return Planned{
		Summary: summary, Cost: cost + "\n\nApprove to start.", Graph: x.u.Graph, Branch: branch,
		Repositories: repositories, Stages: x.stages(waves), Only: only,
		Review: reviewPlan(most, review), Bases: x.bases(), Pending: pending,
	}, nil
}

// commands are those of the evals of built units that the last step of a build
// runs again, as the question lists them.
func (x *step) commands(units []*Unit) []string {
	there := map[string]bool{}
	for _, u := range x.all {
		there[u.Unit] = u.Built.Holds()
	}
	var out []string
	for _, u := range units {
		for _, e := range slices.Concat(u.Evals, u.Shared) {
			if slices.ContainsFunc(e.Needs, func(name string) bool { return !there[name] }) {
				continue
			}
			for _, argv := range e.Commands {
				if c := "  " + shown(argv); !slices.Contains(out, c) {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// reviewOnly is the plan of a build with nothing to build: the last step of a
// build, on the branches as they are, then the review, or what is left to do
// after a recorded one: fixing what it found, or saying its verdict again with
// the evals as they are now. again are the units whose evals that step runs.
func (x *step) reviewOnly(built int, unmerged []Span, units, again []*Unit, branch string) (any, error) {
	recorded := x.in.Recorded
	if recorded != nil && (recorded.Graph != x.u.Graph || !maps.Equal(recorded.Tips, Tips(unmerged))) {
		return refusal("graph-changed", "the design or a build's branch changed since its review was read: run lgs build again")
	}
	owed, err := x.owes(unmerged)
	if err != nil {
		return nil, err
	}
	fix := recorded != nil && owed.Patchable()
	pending := x.pending(owed)
	if why := tooLow(x.in.MaxUSD, "patches"); (fix || pending != nil) && why != "" {
		return refusal("limit", why)
	}
	diff, specs, evals, err := x.sizes(unmerged, units)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
	}
	first := "Review what is built of %s. %s"
	switch {
	case fix:
		first = "Fix what the review of %s found. %s"
	case recorded != nil && pending != nil:
		first = "Check what requires a patched unit of %s. %s"
	case recorded != nil:
		first = "Check the evals of %s again. %s"
	}
	lines := []string{fmt.Sprintf(first, x.u.Project.Name, nothingToBuild(built)), ""}
	var repositories []planRepository
	for _, s := range unmerged {
		for _, r := range x.u.Repositories {
			if r.Name == s.Repository {
				repositories = append(repositories, planRepository{r.Name, r.Path, r.Base, r.From, r.Left})
				lines = append(lines, fmt.Sprintf("%s: %s, from %s to %s.", r.Name, r.From, s.From[:12], s.Tip[:12]))
			}
		}
	}
	lines = append(lines, "", fmt.Sprintf("On those branches: %s.", cut(strings.Join(names, ", "), maxListing)))
	if fix {
		lines = append(lines, "", "To be patched:")
		for _, f := range owed.ToPatch() {
			// Only of a unit whose commands the run has: the others stay.
			if slices.ContainsFunc(again, func(u *Unit) bool { return u.Unit == f.Units[0] }) {
				line := fmt.Sprintf("  %s: %s", f.Units[0], tool.Quoted(f.Title))
				if f.Left != "" {
					line += " (tried before: " + tool.Line(f.Left, maxSaid) + ")"
				}
				lines = append(lines, line)
			}
		}
		lines = append(lines, "A fix is committed to a new branch "+branch+", made only when there is one. Your checkout is not touched.")
	}
	lines = append(lines, "", "First the evals are checked as at the end of a build, and their results recorded; this calls no model.")
	question := func(again []*Unit) string {
		all := slices.Clone(lines)
		if commands := x.commands(again); len(commands) > 0 {
			all = append(append(all, "These commands of the evals run on this machine as you, with no sandbox, on code a model wrote:"), commands...)
		} else {
			all = append(all, "No eval names a command.")
		}
		last := "Then a reviewer that wrote none of it reads the difference and the specs. It changes nothing and runs nothing."
		switch {
		case fix:
			last = "The recorded review is not made again: its findings are patched first."
		case recorded != nil:
			last = "No reviewer and no model is called: the verdict follows from the recorded findings, what was decided of them in Forma and the new results."
		}
		return strings.Join(append(all, "", last), "\n")
	}
	summary, notAgain := question(again), 0
	if len(summary) > maxPlanSummary && x.in.Node != "" {
		part := slices.DeleteFunc(slices.Clone(again), func(u *Unit) bool { return !slices.Contains(x.u.Selected, u.Unit) })
		again, notAgain = part, len(again)-len(part)
		summary = question(again)
	}
	if len(summary) > maxPlanSummary {
		return refusal("too-large", "the question cannot show every command of the evals: name a smaller node, as in 'lgs build <node>'")
	}
	var only []string
	for _, u := range again {
		only = append(only, u.Unit)
	}
	typical, most := reviewEstimate(diff, specs, evals, len(units)), min(reviewMostUSD, x.in.MaxUSD)
	never, err := x.neverReady(unmerged, notAgain)
	if err != nil {
		return nil, err
	}
	n := max(1, len(units))
	patch := patchEstimate(specs/n, maxListing, diff/n, true)
	cost := fmt.Sprintf("The review: typically %.2f USD, at most %.2f. "+
		"Typical is its difference, specs and evals read once and a second look at one finding, at 3 USD a million tokens read and 15 a million written. %s",
		typical, most, roundSaid(patch, typical))
	switch {
	case fix:
		cost = fmt.Sprintf("%s The models may cost at most %.2f USD in all.", roundSaid(patch, typical), x.in.MaxUSD)
	case recorded != nil && pending != nil:
		cost = fmt.Sprintf("The check calls a model, and what it commits is reviewed: at most %.2f USD in all.", x.in.MaxUSD)
	case recorded != nil:
		cost = "No model is called, and nothing is paid."
	case typical > x.in.MaxUSD:
		cost += " The typical cost is over the limit, so there would be no review: --max-cost sets the limit."
	}
	// A recorded review that is fixed from lists them above.
	tried := ""
	if !fix {
		tried = triedBefore(owed.ToPatch())
	}
	switch why, err := x.unprofiled(); {
	case err != nil:
		return nil, err
	case why != "":
		return refusal("unprofiled", why)
	}
	planned := reviewPlan(most, typical)
	planned.Again, planned.Fix = recorded != nil, fix
	return Planned{
		Summary: summary, Cost: cost + never + followUp(pending) + tried + "\n\nApprove to start.", Graph: x.u.Graph, Branch: branch,
		Repositories: repositories, Only: only, Review: planned, ReviewOnly: true, Bases: x.bases(), Pending: pending, Tips: Tips(unmerged),
	}, nil
}

// sizes is the bytes of the difference, the specs and the evals that a review
// of units would read.
func (x *step) sizes(unmerged []Span, units []*Unit) (diff, specs, evals int, err error) {
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
	}
	answer, err := x.t.Units(x.ctx, x.in.Project, "", nil, names...)
	switch {
	case err != nil:
		return 0, 0, 0, err
	case answer.Refused != "":
		return 0, 0, 0, fmt.Errorf("the specs of the units cannot be read: %s", answer.Why)
	case answer.Graph != x.u.Graph:
		return 0, 0, 0, errChanged
	}
	for _, u := range answer.Units {
		if slices.Contains(names, u.Unit) {
			specs += len(u.Spec)
			for _, e := range u.Evals {
				evals += evalSize(e)
			}
		}
	}
	r := &reviewing{ctx: x.ctx, a: x.u, spans: unmerged}
	room := reviewDiff
	for _, s := range unmerged {
		if _, err := r.difference(s, &reviewedRepository{}, &room, maxListing); err != nil {
			return 0, 0, 0, err
		}
	}
	return reviewDiff - room, specs, evals, nil
}

// base is the commit a build of a repository starts from.
func (x *step) base(name string) string {
	for _, r := range x.u.Repositories {
		if r.Name == name {
			return r.Base
		}
	}
	return ""
}

// stages puts the units of the waves in child runs: one for each unit. When
// there are more units than a run has child runs, each wave has an equal part
// of those, and its units are shared among them; when there are more waves than
// child runs, the units are built one after another.
func (x *step) stages(waves [][]*Unit) [][][]planUnit {
	all := slices.Concat(waves...)
	of := func(u *Unit) planUnit {
		p := planUnit{Unit: u.Unit, Repository: u.Repository, Base: x.base(u.Repository), Waits: []string{}, Evals: []string{}}
		for _, w := range u.Waits {
			if slices.ContainsFunc(all, func(o *Unit) bool { return o.Unit == w }) {
				p.Waits = append(p.Waits, w)
			}
		}
		for _, e := range u.Evals {
			p.Evals = append(p.Evals, e.ID)
		}
		return p
	}
	var out [][][]planUnit
	if len(waves) <= childLimit || len(all) <= childLimit {
		for _, wave := range waves {
			n := len(wave)
			if len(all) > childLimit {
				n = min(n, max(1, childLimit/len(waves)))
			}
			batches := make([][]planUnit, n)
			for i, u := range wave {
				batches[i%n] = append(batches[i%n], of(u))
			}
			out = append(out, batches)
		}
		return out
	}
	for part := range slices.Chunk(all, (len(all)+childLimit-1)/childLimit) {
		var batch []planUnit
		for _, u := range part {
			batch = append(batch, of(u))
		}
		out = append(out, [][]planUnit{batch})
	}
	return out
}

// howEstimated is said with the estimate.
const howEstimated = "An estimate, not a price: for each unit one turn of its builder and, where evals need a judge, one of the judge, " +
	"at 3 USD a million tokens read and 15 a million written; reading files and trying again add turns."

// estimate is what the models of the units are expected to cost: each turn
// counted with the unit's spec, the repository's file names and up to 60 KB of
// the files where the unit goes. And what one review of the branch is expected
// to cost, with each unit to build taken to add what a turn writes.
func (x *step) estimate(todo []*Unit, unmerged []Span, standing []*Unit) (units, review float64, err error) {
	sizes := map[string][2]int{} // of the names and of the files, by repository and path
	usd := 0.0
	names := []string{}
	for _, u := range todo {
		names = append(names, u.Unit)
	}
	diff, specsStanding, evals, err := x.sizes(unmerged, standing)
	if err != nil {
		return 0, 0, err
	}
	// One call, however many units there are.
	answer, err := x.t.Units(x.ctx, x.in.Project, "", nil, names...)
	switch {
	case err != nil:
		return 0, 0, err
	case answer.Refused != "":
		return 0, 0, fmt.Errorf("the specs of the units cannot be read: %s", answer.Why)
	case answer.Graph != x.u.Graph:
		return 0, 0, errChanged
	}
	specs := map[string]int{}
	for _, u := range answer.Units {
		specs[u.Unit] = len(u.Spec)
	}
	for _, u := range todo {
		spec := specs[u.Unit]
		key := u.Repository + "\x00" + u.Path
		size, known := sizes[key]
		if !known {
			repo, _ := x.repo(u.Repository)
			if size, err = files(x.ctx, repo.Dir, x.base(u.Repository), u.Path); err != nil {
				return 0, 0, err
			}
			sizes[key] = size
		}
		turns := 1
		if slices.ContainsFunc(u.Evals, func(e Eval) bool { return e.Method == ByJudge }) {
			turns++
		}
		usd += float64(turns) * price.Turn(spec+min(size[0], maxListing)+min(size[1], maxOpened))
		diff += price.WriteTokens * price.BytesPerToken
		specsStanding += spec
		for _, e := range u.Evals {
			evals += evalSize(e)
		}
	}
	return math.Ceil(usd*100) / 100, reviewEstimate(diff, specsStanding, evals, len(todo)+len(standing)), nil
}

// files is the bytes of the names of a repository's files at a commit, and of
// the files under a path of it. Nothing is fetched: a file of a partial clone
// that is not on the machine is not counted.
func files(ctx context.Context, repo, commit, under string) ([2]int, error) {
	var out [2]int
	if repo == "" || commit == "" {
		return out, nil
	}
	list, err := tool.GitRead(ctx, repo, nil, "ls-tree", "-r", "-l", "-z", "--full-tree", commit)
	if err != nil {
		return out, fmt.Errorf("read %s: git ls-tree: %w", tool.Quoted(repo), err)
	}
	under = strings.Trim(under, "/")
	if under == "." {
		under = ""
	}
	for _, entry := range strings.Split(string(list), "\x00") {
		head, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(head)
		if !ok || len(fields) != 4 {
			continue
		}
		out[0] += len(name) + 3
		if n, err := strconv.Atoi(fields[3]); err == nil && (under == "" || name == under || strings.HasPrefix(name, under+"/")) {
			out[1] += n
		}
	}
	return out, nil
}

// summary is what the person approves, without the cost.
func (x *step) summary(waves [][]*Unit, again []*Unit, notAgain int, reasons map[string]string, repositories []planRepository, branch string, done []string, brief bool) string {
	built := len(done)
	if len(waves) == 0 {
		return nothingToBuild(built)
	}
	units, judged, skipped, none := 0, 0, 0, 0
	var commands, lines []string
	unmet := map[string]string{} // accept lines, and a unit each lacks
	// What is there when the build ends, if every unit of it passes: also what
	// is built outside the node that is named.
	there := map[string]bool{}
	for _, u := range x.all {
		if u.Built.Holds() {
			there[u.Unit] = true
		}
	}
	for _, wave := range waves {
		for _, u := range wave {
			there[u.Unit] = true
		}
	}
	missing := func(e Eval) string {
		for _, name := range e.Needs {
			if !there[name] {
				return name
			}
		}
		return ""
	}
	counted := map[string]bool{}
	count1 := func(e Eval) {
		if !counted[e.ID] {
			counted[e.ID] = true
			switch e.Method {
			case ByJudge:
				judged++
			case NotRun:
				skipped++
			}
		}
	}
	// The commands of an eval that can be run.
	list := func(e Eval) {
		if missing(e) != "" {
			return
		}
		for _, argv := range e.Commands {
			if c := "  " + shown(argv); !slices.Contains(commands, c) {
				commands = append(commands, c)
			}
		}
	}
	for i, wave := range waves {
		var names []string
		for _, u := range wave {
			units++
			names = append(names, fmt.Sprintf("%s (%s, %s)", u.Unit, u.Repository, reasons[u.Unit]))
			if len(u.Evals) == 0 {
				none++
			}
			for _, e := range u.Evals {
				list(e)
				if name := missing(e); name != "" {
					unmet[e.ID] = name
					e.Method = NotRun
				}
				count1(e)
			}
			// An accept line another unit owns is run by this one's build too.
			for _, e := range u.Shared {
				list(e)
				if name := missing(e); name != "" {
					unmet[e.ID] = name
				}
			}
		}
		lines = append(lines, fmt.Sprintf("Wave %d: %s", i+1, strings.Join(names, ", ")))
	}
	head := []string{fmt.Sprintf("Build %s of %s from the graph; %d built and current.", count(units, "unit"), x.u.Project.Name, built), ""}
	for _, r := range repositories {
		from := r.Base[:12]
		if r.From != "" {
			from = r.From + " (" + from + "), which holds builds that are not merged"
		}
		head = append(head, fmt.Sprintf("%s: new branch %s from %s. Your checkout is not touched.", r.Name, branch, from))
		if r.Left != "" {
			head = append(head, "  "+r.Left+" is not merged and your checkout has moved past where it started: what it built is built again.")
		}
	}
	for _, u := range again {
		for _, e := range slices.Concat(u.Evals, u.Shared) {
			list(e)
		}
	}
	// An accept line of a unit that is built, that a unit of this build completes.
	for _, wave := range waves {
		for _, u := range wave {
			for _, e := range u.Shared {
				if missing(e) == "" {
					count1(e)
				}
			}
		}
	}
	head = append(head, "")
	switch {
	case len(commands) > 0 && brief:
		head = append(head, "These commands of the evals run on this machine as you, with no sandbox, on code a model wrote"+
			" (those of units built before run again at the end):")
		head = append(head, commands...)
	case len(commands) > 0:
		head = append(head, "These commands of the evals run on this machine as you, with no sandbox, on code a model wrote, when their"+
			" unit is built or built on, and again at the end:")
		often := x.often(waves, again, func(e Eval) bool { return missing(e) == "" })
		for _, c := range commands {
			head = append(head, fmt.Sprintf("%s  (about %s)", c, count(often[strings.TrimPrefix(c, "  ")], "time")))
		}
	default:
		head = append(head, "No eval names a command.")
	}
	if notAgain > 0 {
		head = append(head, fmt.Sprintf("Built before and outside this part: %s. The question has no room for their commands:"+
			" they are not run again, and are recorded as skipped.", count(notAgain, "unit")))
	}
	head = append(head, "", fmt.Sprintf("Evals a judge reads the code for, not the builder: %d. Evals that cannot be run and are skipped: %d."+
		" Units with no eval: %d.", judged, skipped, none), "")
	apart := map[string]bool{}
	for _, wave := range waves {
		for _, u := range wave {
			for _, e := range slices.Concat(u.Evals, u.Shared) {
				if e.Why == Apart {
					apart[e.ID] = true
				}
			}
		}
	}
	// A few are named and the rest counted: they must not fill the gate.
	few := func(ids []string, say func(id string) string, rest string) {
		for i, id := range ids {
			if i == maxNamed {
				head = append(head, fmt.Sprintf("%d more %s.", len(ids)-i, rest), "")
				break
			}
			head = append(head, say(id), "")
		}
	}
	few(slices.Sorted(maps.Keys(apart)), func(id string) string {
		return id + " is about units in more than one repository: no build runs it, and it is skipped."
	}, "are about units in more than one repository and are skipped")
	few(slices.Sorted(maps.Keys(unmet)), func(id string) string {
		return fmt.Sprintf("%s needs %s, which this build does not build: it is not run.", id, unmet[id])
	}, "need a unit this build does not build and are not run")
	if n := len(x.u.Unowned); n > 0 && brief {
		head = append(head, fmt.Sprintf("Evals of nodes that are no unit, which no build runs, and which are skipped: %d.", n), "")
	} else if n > 0 {
		named := x.t.unowned(x.ctx, x.u.Project.Folder, x.u.Unowned[:min(n, maxNamed)])
		if n > maxNamed {
			named = append(named, fmt.Sprintf("and %d more", n-maxNamed))
		}
		head = append(head, "Not checked by a build, as their nodes are no unit: "+strings.Join(named, "; ")+" "+unownedHelps(x.u.Project.Name, x.u.Project.Folder), "")
	}
	return strings.Join(append(head, lines...), "\n") + "\n\nNothing is merged, pushed or deleted."
}

func nothingToBuild(built int) string {
	verb := "are"
	if built == 1 {
		verb = "is"
	}
	return fmt.Sprintf("Nothing to build: %s %s built and current.", count(built, "unit"), verb)
}

// shown is a command as the question shows it. An argument with a character
// that is not printed, which could hide what runs, is shown quoted.
func shown(argv []string) string {
	words := slices.Clone(argv)
	for i, word := range words {
		if strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsPrint(r) }) {
			words[i] = strconv.QuoteToASCII(word)
		}
	}
	return strings.Join(words, " ")
}
