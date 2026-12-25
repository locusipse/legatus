package handoff

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/price"
	"github.com/locusipse/legatus/internal/tool"
)

// The limits of one forma build.
const (
	mostUnits  = 60
	DefaultUSD = 10.0 // when no --max-cost is given
	MostUSD    = 50.0
	LeastUSD   = 0.05
)

// Build is one forma build of a handoff.
type Build struct {
	Node     string   `json:"node"` // given to forma build --node
	Name     string   `json:"name"`
	Units    []string `json:"units"` // those this build is to build
	MaxUSD   float64  `json:"max_usd"`
	Estimate float64  `json:"estimate_usd,omitempty"`

	waves [][]*Unit
	plan  Answer
}

// Plan is how a cluster is built.
type Plan struct {
	Project links.Project
	Node    Node
	Graph   string
	Branch  string // the branch of the first build
	// Repositories are those that get a branch, and Built the units that are
	// built and current.
	Repositories []Repository
	Built        int
	Builds       []Build
	// Whole says that forma plans the node as one, so that it can list all units.
	Whole bool
}

// Units is how many units the builds build.
func (p Plan) Units() int {
	n := 0
	for _, b := range p.Builds {
		n += len(b.Units)
	}
	return n
}

// Digest names what the plan does.
func (p Plan) Digest() string {
	type build struct {
		Node  string
		Units []string
		USD   float64
	}
	var builds []build
	for _, b := range p.Builds {
		builds = append(builds, build{b.Node, b.Units, b.MaxUSD})
	}
	var bases []string
	for _, r := range p.Repositories {
		bases = append(bases, r.Name+" "+r.Base)
	}
	return tool.Digest([]any{p.Project.ID, p.Node.ID, p.Graph, p.Branch, bases, builds})
}

// cluster gathers the units of a node that are to be built, and the nodes
// whose builds may make up its plan: the node itself and, where it is more than
// one build takes or forma shows, the nodes under it.
type cluster struct {
	t       Tools
	project links.Project
	units   []*Unit
	seen    map[string]bool
	graph   string
	branch  string
	repos   []Repository
	built   map[string]bool
	nodes   []grouped
	plans   map[string]Answer // by node, as asked
}

// grouped is a node with the plan of a build of it.
type grouped struct {
	node Node
	plan Answer
}

func (c *cluster) plan(ctx context.Context, node string) (Answer, error) {
	if a, ok := c.plans[node]; ok {
		return a, nil
	}
	a, err := c.t.Plan(ctx, c.project.ID, node)
	if err == nil {
		c.plans[node] = a
	}
	return a, err
}

func (c *cluster) add(a Answer) {
	c.graph, c.branch = a.Graph, a.Branch
	for _, u := range a.Units() {
		if !c.seen[u.Name] {
			c.seen[u.Name] = true
			c.units = append(c.units, u)
		}
	}
	for _, r := range a.Repositories {
		if !slices.ContainsFunc(c.repos, func(x Repository) bool { return x.Name == r.Name }) {
			c.repos = append(c.repos, r)
		}
	}
	for _, name := range a.Built {
		c.built[name] = true
	}
}

func (c *cluster) gather(ctx context.Context, node Node, top bool) (*Answer, error) {
	a, err := c.plan(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	switch {
	case a.Refused == "":
		c.add(a)
		c.nodes = append(c.nodes, grouped{node, a})
		if len(a.Units()) <= mostUnits {
			return &a, nil
		}
		// Every unit is known: only the nodes that group others are asked for.
		children, err := c.t.children(ctx, c.project, node.ID)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			under, err := c.t.children(ctx, c.project, child.ID)
			if err == nil && len(under) > 0 {
				_, err = c.gather(ctx, child, false)
			}
			if err != nil {
				return nil, err
			}
		}
		return &a, nil
	case a.Refused == noUnit && !top:
		return nil, nil
	case a.Refused != tooLarge:
		return nil, a.Refusal()
	}
	children, err := c.t.children(ctx, c.project, node.ID)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return nil, fmt.Errorf("%s is more than one build takes and has nothing under it to build in parts: %s", tool.Quoted(node.Name), tool.Line(a.Why, maxText))
	}
	for _, child := range children {
		if _, err := c.gather(ctx, child, false); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// Make plans the builds of the node of a green cluster. total is the limit on
// all of them, or 0 for the usual limit of each. A plan with no build has
// nothing left to build.
func (t Tools) Make(ctx context.Context, p links.Project, g Green, total float64) (Plan, error) {
	out := Plan{Project: p, Node: *g.Node, Graph: g.Graph}
	c := &cluster{t: t, project: p, seen: map[string]bool{}, built: map[string]bool{}, plans: map[string]Answer{}}
	whole, err := c.gather(ctx, *g.Node, true)
	if err != nil {
		return out, err
	}
	if c.graph != "" && c.graph != g.Graph {
		return out, errors.New("the graph changed while it was read; run this again")
	}
	out.Branch, out.Repositories, out.Built, out.Whole = c.branch, c.repos, len(c.built), whole != nil
	switch {
	case len(c.units) == 0:
		return out, nil
	case whole != nil && len(c.units) <= mostUnits:
		out.Builds = []Build{{Node: g.Node.ID, Name: g.Node.Name, plan: *whole, waves: whole.Waves}}
		for _, u := range c.units {
			out.Builds[0].Units = append(out.Builds[0].Units, u.Name)
		}
	default:
		if out.Builds, err = c.split(ctx); err != nil {
			return out, err
		}
	}
	return out, t.price(ctx, &out, total)
}

// split cuts the cluster into builds forma takes, in an order in which each
// builds on those before it. A build is that of one node, which builds all its
// units require too. The largest that fits is taken first: a node that groups
// units, or else the node of one unit.
func (c *cluster) split(ctx context.Context) ([]Build, error) {
	byName := map[string]*Unit{}
	for _, u := range c.units {
		byName[u.Name] = u
	}
	covered := map[string]bool{}
	// reach is how many units, not covered yet, a unit is or requires.
	reach := func(u *Unit) int {
		seen := map[string]bool{}
		var walk func(*Unit)
		walk = func(u *Unit) {
			if u == nil || seen[u.Name] || covered[u.Name] {
				return
			}
			seen[u.Name] = true
			for _, w := range u.Waits {
				walk(byName[w])
			}
		}
		walk(u)
		return len(seen)
	}
	fresh := func(u *Unit) bool { return !covered[u.Name] }
	var builds []Build
	for len(covered) < len(c.units) {
		type candidate struct {
			id, name string
			n        int
		}
		var list []candidate
		add := func(id, name string, n int) {
			if n > 0 && n <= mostUnits {
				list = append(list, candidate{id, name, n})
			}
		}
		for _, x := range c.nodes {
			n := 0
			for _, u := range x.plan.Units() {
				if fresh(u) {
					n++
				}
			}
			add(x.node.ID, x.node.Name, n)
		}
		for _, u := range c.units {
			if fresh(u) {
				add(u.ID, u.Name, reach(u))
			}
		}
		slices.SortStableFunc(list, func(a, b candidate) int { return cmp.Compare(b.n, a.n) })
		found := false
		for _, x := range list {
			// forma says what that build takes: more than the unit requires
			// when the node has units under it.
			a, err := c.plan(ctx, x.id)
			if err != nil {
				return nil, err
			}
			if a.Refused != "" {
				continue
			}
			b := Build{Node: x.id, Name: x.name}
			b.take(a, fresh)
			if len(b.Units) == 0 || len(b.Units) > mostUnits {
				continue
			}
			for _, name := range b.Units {
				covered[name] = true
				if byName[name] == nil {
					byName[name] = &Unit{Name: name}
					c.units = append(c.units, byName[name])
				}
			}
			builds = append(builds, b)
			found = true
			break
		}
		if !found {
			return nil, fmt.Errorf("the cluster cannot be cut into builds that forma takes (at most %d units each): hand over a node under it", mostUnits)
		}
	}
	return builds, nil
}

// take gives a build the plan of its node, and the units of it that are wanted.
func (b *Build) take(a Answer, wanted func(*Unit) bool) {
	b.plan, b.Units, b.waves = a, nil, nil
	for _, wave := range a.Waves {
		var units []*Unit
		for _, u := range wave {
			if wanted(u) {
				units = append(units, u)
				b.Units = append(b.Units, u.Name)
			}
		}
		if len(units) > 0 {
			b.waves = append(b.waves, units)
		}
	}
}

// What a turn of a build is given at most: of the files it opens, and of the
// names of the repository's files.
const (
	mostOpened  = 60_000
	mostListing = 12_000
)

// howEstimated is said wherever an estimate is.
const howEstimated = "An estimate, not a price: for each unit one model turn of its builder and, where evals need a judge, " +
	"one of the judge, the fewest it takes; each counted with the unit's spec, the repository's file names and up to 60 KB of the files " +
	"where the unit goes, at 3 USD a million tokens read and 15 a million written. A builder is given files only when it asks, " +
	"in another turn; that and trying again add turns."

// price estimates each build and gives each its limit.
func (t Tools) price(ctx context.Context, p *Plan, total float64) error {
	bases := map[string]Repository{}
	for _, r := range p.Repositories {
		bases[r.Name] = r
	}
	sizes := map[string][2]int{} // of the names and of the files, by repository and path
	sum := 0.0
	for i := range p.Builds {
		b := &p.Builds[i]
		usd := 0.0
		for _, wave := range b.waves {
			for _, u := range wave {
				spec, err := t.spec(ctx, p.Project.ID, u.Name, p.Graph)
				if err != nil {
					return err
				}
				key := u.Repository + "\x00" + u.Path
				size, known := sizes[key]
				if !known {
					r := bases[u.Repository]
					if size, err = files(ctx, r.Path, r.Base, u.Path); err != nil {
						return err
					}
					sizes[key] = size
				}
				turns := 1
				if slices.ContainsFunc(u.Evals, func(e Eval) bool { return e.Method == "judge" }) {
					turns++
				}
				usd += float64(turns) * price.Turn(spec+min(size[0], mostListing)+min(size[1], mostOpened))
			}
		}
		b.Estimate = math.Ceil(usd*100) / 100
		sum += b.Estimate
	}
	for i := range p.Builds {
		b := &p.Builds[i]
		b.MaxUSD = DefaultUSD
		if total > 0 {
			b.MaxUSD = math.Floor(math.Min(MostUSD, total*b.Estimate/sum)*100) / 100
		}
		if b.MaxUSD < LeastUSD {
			return fmt.Errorf("a limit of %.2f USD leaves less than %.2f for one of the %d builds; give a higher --max-cost", total, LeastUSD, len(p.Builds))
		}
	}
	return nil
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

// maxPage is how many bytes the gate holds, and tailRoom what is left for all
// that follows the units.
const (
	maxPage  = 14_000
	tailRoom = 3_500
	// maxBuildsShown is how many builds the gate words one by one.
	maxBuildsShown = 10
)

// Head is the first part of the gate: the cluster, the branch and the units.
func (p Plan) Head() string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	line("Hand over %s (%s) of project %s to be built.", tool.Quoted(p.Node.Name), tool.Line(p.Node.Kind, 40), tool.Quoted(p.Project.Name))
	line("%d units to build, %d built and current. forma green: green.", p.Units(), p.Built)
	line("")
	for i, r := range p.Repositories {
		if i == 10 {
			line("and %d more repositories", len(p.Repositories)-i)
			break
		}
		line("%s: new branch %s", tool.Quoted(r.Name), tool.Line(p.Branch, 80))
		if r.From != "" {
			line("  it goes on from %s, which holds builds made before and not merged", tool.Line(r.From, 80))
		}
		if r.Left != "" {
			line("  %s is not merged and is not gone on from: what it built is built again", tool.Line(r.Left, 80))
		}
	}
	if len(p.Builds) > 1 {
		line("")
		line("One build cannot hold this: %d builds, one after another, each on a new branch from the one before it.", len(p.Builds))
	}
	hidden := 0
	for i, x := range p.Builds {
		head := ""
		if len(p.Builds) > 1 {
			head = fmt.Sprintf("\nBuild %d, of %s: estimate %.2f USD, limit %.2f USD", i+1, tool.Quoted(x.Name), x.Estimate, x.MaxUSD)
		}
		if b.Len()+len(head) > maxPage-tailRoom {
			hidden += len(x.Units)
			continue
		}
		if head != "" {
			line("%s", head)
		} else {
			line("")
		}
		for n, wave := range x.waves {
			byRepo := map[string][]string{}
			var repos []string
			for _, u := range wave {
				if byRepo[u.Repository] == nil {
					repos = append(repos, u.Repository)
				}
				byRepo[u.Repository] = append(byRepo[u.Repository], u.Name)
			}
			for _, repo := range repos {
				start := fmt.Sprintf("Wave %d, %s: ", n+1, tool.Quoted(repo))
				shown := 0
				text := start
				for _, name := range byRepo[repo] {
					next := tool.Quoted(name) + ", "
					if b.Len()+len(text)+len(next) > maxPage-tailRoom {
						break
					}
					text += next
					shown++
				}
				hidden += len(byRepo[repo]) - shown
				if shown > 0 {
					line("%s", strings.TrimSuffix(text, ", "))
				}
			}
		}
	}
	if hidden > 0 {
		how := "Forma cannot list them in one either: hand over a node under this one to see all of its units."
		if p.Whole {
			how = fmt.Sprintf("'lgts forma build-step plan %s --node %s' lists them.", p.Project.ID, tool.Line(p.Node.ID, 80))
		}
		line("Cut here: %d more units are not shown. %s", hidden, how)
	}
	return b.String()
}

// Tail is the rest of the gate, after what the dry run found.
func (p Plan) Tail() string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	estimate, limit := 0.0, 0.0
	var above []string
	for i, x := range p.Builds {
		estimate += x.Estimate
		limit += x.MaxUSD
		if x.Estimate > x.MaxUSD {
			above = append(above, strconv.Itoa(i+1))
		}
	}
	each := ""
	if n := len(p.Builds); n > 1 {
		var parts []string
		for i, x := range p.Builds[:min(n, maxBuildsShown)] {
			parts = append(parts, fmt.Sprintf("build %d %.2f of %.2f", i+1, x.Estimate, x.MaxUSD))
		}
		if n > maxBuildsShown {
			parts = append(parts, fmt.Sprintf("and %d builds more", n-maxBuildsShown))
		}
		each = " (estimate of limit: " + strings.Join(parts, ", ") + ")"
	}
	line("Estimate: %.2f USD%s. %s", estimate, each, howEstimated)
	line("Limit: at most %.2f USD in all, each build run once; forma build enforces it. A build that ends early and is gone on with "+
		"has its limit again, on top of what was spent. --max-cost sets it, at most %.0f for one build.", limit, MostUSD)
	if len(above) > 0 {
		line("The estimate is above the limit of build %s: it may stop before its end.", tool.Line(strings.Join(above, ", "), 200))
	}
	line("")
	line("forma green is a mechanical check: gaps that only a judgment finds are not checked.")
	asks := "forma build runs in your terminal and asks once more"
	if n := len(p.Builds); n > 1 {
		asks = fmt.Sprintf("forma build runs in your terminal for each of the %d builds, and asks once more before each of them", n)
	}
	line("After you approve, %s, with the commands it will run as you, before anything is written. Nothing is merged or pushed.", asks)
	line("Rejecting changes nothing.")
	return b.String()
}
