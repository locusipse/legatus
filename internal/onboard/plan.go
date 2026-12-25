package onboard

// A proposal is checked here by code, and worded for the person who approves
// it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// The limits of the work, in USD. A turn's and the number of turns of the
// judgement are those the workflow keeps.
const (
	DefaultMaxUSD = 20.0
	MostMaxUSD    = 500.0
	LeastUSD      = 0.05
	mostExtract   = 50.0 // forma extract takes no more for one project
)

// Reply is what a model, or a saved plan, proposes.
type Reply struct {
	Projects []Proposed `json:"projects"`
	Requires []Judged   `json:"requires"`
}

// Proposed is one project of a reply.
type Proposed struct {
	Name string `json:"name"`
	// Existing says that Name is a project there already is, which gains the
	// repositories.
	Existing     bool     `json:"existing"`
	Repositories []string `json:"repositories"`
	Why          string   `json:"why"`
}

// Judged is a requirement that no file states.
type Judged struct {
	From string `json:"from"`
	To   string `json:"to"`
	Why  string `json:"why"`
}

// Member is one repository a project gains.
type Member struct {
	Path string `json:"path"`
	Dir  string `json:"dir"`
	As   string `json:"as"` // its name in the project
}

// Planned is one project of a plan.
type Planned struct {
	Name     string   `json:"name"`
	ID       string   `json:"id,omitempty"` // of an existing one
	Existing bool     `json:"existing,omitempty"`
	Members  []Member `json:"members"`
	Why      string   `json:"why,omitempty"`
	Turns    int      `json:"turns"`
	Estimate float64  `json:"estimate_usd"`
}

// Link is a requirement between two projects and where it comes from.
type Link struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Read   []string `json:"read,omitempty"`   // the files that state it
	Judged string   `json:"judged,omitempty"` // or why a model says so
}

func (l Link) source() string {
	if len(l.Read) > 0 {
		shown := l.Read
		more := ""
		if len(shown) > 3 {
			shown, more = shown[:3], fmt.Sprintf(" and %d more", len(l.Read)-3)
		}
		quoted := make([]string, len(shown))
		for i, f := range shown {
			quoted[i] = tool.Quoted(f)
		}
		return "read from " + strings.Join(quoted, ", ") + more
	}
	return "judged: " + tool.Line(l.Judged, 200)
}

// Plan is what approving does.
type Plan struct {
	Projects []Planned `json:"projects"`
	Links    []Link    `json:"links"`
}

// nameForm is what forma takes as the name of a project or a repository.
var nameForm = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,59}$`)

var unnameable = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// repositoryName is a name forma takes for the repository at p.
func repositoryName(p string, taken map[string]bool) string {
	clean := func(s string) string {
		s = strings.TrimLeft(unnameable.ReplaceAllString(s, "-"), ".-")
		if s == "" {
			s = "repository"
		}
		return s[:min(len(s), 50)]
	}
	parts := strings.Split(p, "/")
	name := clean(parts[len(parts)-1])
	if taken[strings.ToLower(name)] {
		name = clean(strings.Join(parts, "-"))
	}
	base := name
	for i := 2; taken[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	taken[strings.ToLower(name)] = true
	return name
}

// ParseReply reads a reply and refuses what is not one.
func ParseReply(data []byte) (Reply, error) {
	var r Reply
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("it is not the object that is asked for: %w", err)
	}
	return r, nil
}

// maxProblems is how many mistakes of a reply are named at once.
const maxProblems = 10

// Plan checks a reply against the facts and makes the plan of it: each new
// repository in exactly one project, no unknown name, and every dependency a
// file states between two projects kept as it is stated. An error says what
// is wrong, for another proposal.
func (f *Facts) Plan(r Reply) (Plan, error) {
	var problems []string
	wrong := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	fresh, _ := f.New()
	want := map[string]bool{}
	for _, repo := range fresh {
		want[repo.Path] = true
	}
	existing := map[string][]Project{}
	for _, p := range f.Projects {
		existing[strings.ToLower(p.Name)] = append(existing[strings.ToLower(p.Name)], p)
	}
	in := map[string]string{} // repository path to project name
	for _, repo := range f.Repositories {
		if repo.Held != nil {
			in[repo.Path] = repo.Held.Name
		}
	}
	var plan Plan
	named := map[string]bool{}
	placed := map[string]bool{}
	for _, p := range r.Projects {
		key := strings.ToLower(p.Name)
		out := Planned{Name: p.Name, Why: tool.Line(p.Why, 300), Existing: p.Existing}
		taken := map[string]bool{}
		switch have := existing[key]; {
		case named[key]:
			wrong("two projects are named %s", tool.Quoted(p.Name))
		case p.Existing && (len(have) != 1 || have[0].Name != p.Name):
			wrong("%s is not the name of one existing project", tool.Quoted(p.Name))
		case p.Existing:
			out.ID = have[0].ID
			for _, repo := range have[0].Repositories {
				taken[strings.ToLower(repo.Name)] = true
			}
		case !nameForm.MatchString(p.Name):
			wrong("%s is not a project name: letters, digits, dots, hyphens and underscores, at most 60, not starting with a dot or a hyphen", tool.Quoted(p.Name))
		case len(have) > 0:
			wrong("a project named %s already exists: add to it, or take another name", tool.Quoted(p.Name))
		}
		named[key] = true
		if len(p.Repositories) == 0 {
			wrong("project %s has no repository", tool.Quoted(p.Name))
		}
		for _, path := range p.Repositories {
			switch {
			case !want[path]:
				wrong("%s is not one of the repositories to place", tool.Quoted(path))
			case placed[path]:
				wrong("%s is in two projects: a repository is in one", tool.Quoted(path))
			default:
				placed[path], in[path] = true, p.Name
				out.Members = append(out.Members, Member{Path: path, Dir: f.Repository(path).Dir, As: repositoryName(path, taken)})
			}
		}
		plan.Projects = append(plan.Projects, out)
	}
	for _, repo := range fresh {
		if !placed[repo.Path] {
			wrong("%s is in no project", tool.Quoted(repo.Path))
		}
	}
	known := func(name string) bool {
		for _, p := range plan.Projects {
			if p.Name == name {
				return true
			}
		}
		have := existing[strings.ToLower(name)]
		return len(have) == 1 && have[0].Name == name
	}

	// What files state comes first, and only where one side is new: what two
	// projects there already are need is theirs.
	at := map[[2]string]int{}
	for _, d := range f.Dependencies {
		from, to := in[d.From], in[d.To]
		if from == "" || to == "" || from == to || !placed[d.From] && !placed[d.To] {
			continue
		}
		k := [2]string{from, to}
		i, ok := at[k]
		if !ok {
			i = len(plan.Links)
			at[k] = i
			plan.Links = append(plan.Links, Link{From: from, To: to})
		}
		plan.Links[i].Read = append(plan.Links[i].Read, d.From+"/"+d.File)
	}
	for _, j := range r.Requires {
		k := [2]string{j.From, j.To}
		_, stated := at[k]
		_, turned := at[[2]string{j.To, j.From}]
		switch {
		case !known(j.From) || !known(j.To):
			wrong("the requirement of %s by %s names a project that there is none of", tool.Quoted(j.To), tool.Quoted(j.From))
		case j.From == j.To:
			wrong("%s cannot require itself", tool.Quoted(j.From))
		case stated: // the files say it already
		case turned:
			wrong("files state that %s requires %s, not the reverse", tool.Quoted(j.To), tool.Quoted(j.From))
		case strings.TrimSpace(j.Why) == "":
			wrong("the requirement of %s by %s gives no reason", tool.Quoted(j.To), tool.Quoted(j.From))
		default:
			at[k] = len(plan.Links)
			plan.Links = append(plan.Links, Link{From: j.From, To: j.To, Judged: tool.Line(j.Why, 300)})
		}
	}
	if len(problems) > 0 {
		if n := len(problems) - maxProblems; n > 0 {
			problems = append(problems[:maxProblems], fmt.Sprintf("and %d more", n))
		}
		return Plan{}, errors.New(strings.Join(problems, "; "))
	}
	for i := range plan.Projects {
		plan.Projects[i].Turns, plan.Projects[i].Estimate = f.estimate(plan.Projects[i])
	}
	return plan, nil
}

// What an estimate is made of. A turn of extract reads at most readBytes of
// facts beside what a host always sends, and writes a proposal.
const (
	readBytes     = 60_000
	hostTokens    = 10_000
	writeTokens   = 4_000
	readUSD       = 3.0 / 1e6  // per token read
	writeUSD      = 15.0 / 1e6 // per token written
	filesASystem  = 150
	mostSystems   = 8
	bytesPerFile  = 60
	bytesAtLeast  = 2_000
	bytesPerToken = 4
)

// estimate guesses the turns and the cost of extracting a project: one turn
// for the atlas and two for each system, of which there is guessed one for
// each repository or each filesASystem files, whichever is more.
func (f *Facts) estimate(p Planned) (int, float64) {
	files, repos := 0, len(p.Members)
	for _, m := range p.Members {
		if r := f.Repository(m.Path); r != nil {
			files += r.Files
		}
	}
	for _, r := range f.Repositories {
		if p.Existing && r.Held != nil && r.Held.ID == p.ID {
			files, repos = files+r.Files, repos+1
		}
	}
	systems := min(mostSystems, max(repos, int(math.Ceil(float64(files)/filesASystem)), 1))
	turns := 1 + 2*systems
	read := min(readBytes, bytesAtLeast+bytesPerFile*files)
	usd := float64(turns) * (float64(hostTokens+read/bytesPerToken)*readUSD + writeTokens*writeUSD)
	return turns, math.Ceil(usd*100) / 100
}

// howEstimated is said wherever an estimate is.
const howEstimated = "An estimate, not a price: one model turn for a project's atlas and two for each of its systems " +
	"(guessed as one per repository or per 150 files, at most 8), each reading up to 60 KB of facts, at 3 USD a million " +
	"tokens read and 15 a million written. Corrections add turns; a turn costs at most 1 USD."

// maxPage is how many bytes one question holds.
const maxPage = 14_000

// Limits is what a run may spend: max in all, of which spent is gone.
type Limits struct {
	Max   float64 `json:"max_cost_usd"`
	Spent float64 `json:"spent_usd"`
}

// Pages words a plan for the person, in as many questions as it takes: none
// of it is cut.
func (f *Facts) Pages(plan Plan, limits Limits) []string {
	members := 0
	for _, p := range plan.Projects {
		members += len(p.Members)
	}
	lines := []string{fmt.Sprintf("%d repositories of %s go into %d projects.", members, tool.Quoted(f.Folder), len(plan.Projects)), ""}
	total := 0.0
	for i, p := range plan.Projects {
		kind := "new"
		if p.Existing {
			kind = "exists, gains"
		}
		lines = append(lines, fmt.Sprintf("%d. %s (%s), extraction estimate %.2f USD in %d turns", i+1, tool.Quoted(p.Name), kind, p.Estimate, p.Turns))
		if p.Why != "" {
			lines = append(lines, "   why: "+p.Why)
		}
		for _, m := range p.Members {
			lines = append(lines, "   - "+tool.Quoted(m.Path))
		}
		total += p.Estimate
	}
	lines = append(lines, "")
	if len(plan.Links) == 0 {
		lines = append(lines, "No project requires another.")
	}
	for _, l := range plan.Links {
		lines = append(lines, fmt.Sprintf("%s requires %s, %s", tool.Quoted(l.From), tool.Quoted(l.To), l.source()))
	}
	_, notes := f.Task()
	lines = append(append(lines, f.Skipped...), notes...)
	lines = append(lines, "", "Approving writes this, and nothing in any repository:",
		"  - each new project is a folder of its own in Forma's home, made and registered with forma",
		"  - each requirement is kept as a note (a drop), committed in the requiring project; no link exists until the other project exposes an item")
	lines = append(lines, "",
		fmt.Sprintf("Extracting all of them: estimate %.2f USD. %s", total, howEstimated),
		fmt.Sprintf("Limit: at most %.2f USD in all, of which %.2f is spent on this proposal; extraction cannot pass the rest. --max-cost sets it.", limits.Max, limits.Spent))
	lines = append(lines, "", "Approving goes on to the choice of which to extract now; nothing is written before that choice.",
		"Rejecting changes nothing; a reason asks for another proposal.")
	var pages []string
	page := ""
	for _, line := range lines {
		if page != "" && len(page)+len(line)+1 > maxPage {
			pages = append(pages, page)
			page = ""
		}
		page += line + "\n"
	}
	return append(pages, page)
}

// Question asks which projects to extract.
func Question(plan Plan, limits Limits) string {
	total := 0.0
	for _, p := range plan.Projects {
		total += p.Estimate
	}
	text := fmt.Sprintf("Which projects should be extracted now? Answer all, none, or their numbers or names with commas between. "+
		"The rest are only registered. Add 'limit N' to lower the limit of %.2f USD. Estimate for all of them: %.2f USD.",
		limits.Max, total)
	for i, p := range plan.Projects {
		line := fmt.Sprintf("\n%d. %s, estimate %.2f USD", i+1, tool.Quoted(p.Name), p.Estimate)
		if len(text)+len(line) > maxPage {
			return text + fmt.Sprintf("\nand %d more, numbered as in the plan", len(plan.Projects)-i)
		}
		text += line
	}
	return text
}

// Choice is the projects to extract and what each may cost.
type Choice struct {
	Names []string           `json:"extract"`
	USD   map[string]float64 `json:"shares"`
	Max   float64            `json:"max_cost_usd"`
	Notes []string           `json:"notes"`
}

var limitWords = regexp.MustCompile(`(?i)[,;]?\s*\blimit\s+\$?([0-9]+(?:\.[0-9]+)?)\s*(?:usd)?\s*$`)

// Select reads the person's words about which projects to extract.
func Select(plan Plan, words string, limits Limits) (Choice, error) {
	max := limits.Max
	words = strings.TrimSpace(words)
	if m := limitWords.FindStringSubmatch(words); m != nil {
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return Choice{}, errors.New("the limit is not a number")
		}
		max = math.Min(max, n)
		words = strings.TrimSpace(words[:len(words)-len(m[0])])
	}
	var names, unknown []string
	switch strings.ToLower(words) {
	case "all":
		for _, p := range plan.Projects {
			names = append(names, p.Name)
		}
	case "none":
	case "":
		return Choice{}, errors.New("answer all, none, or numbers or names")
	default:
		for _, w := range strings.Split(words, ",") {
			w = strings.TrimSpace(w)
			i := slices.IndexFunc(plan.Projects, func(p Planned) bool { return p.Name == w })
			if n, err := strconv.Atoi(w); i < 0 && err == nil && n >= 1 && n <= len(plan.Projects) {
				i = n - 1
			}
			switch {
			case w == "":
			case i < 0:
				unknown = append(unknown, tool.Quoted(w))
			case !slices.Contains(names, plan.Projects[i].Name):
				names = append(names, plan.Projects[i].Name)
			}
		}
	}
	if len(unknown) > 0 {
		return Choice{}, fmt.Errorf("no project is %s", strings.Join(unknown, ", "))
	}
	return share(plan, names, Limits{max, limits.Spent}), nil
}

// share gives each chosen project its part of what is left, by its estimate.
// forma extract is started with that part as its limit, so that together they
// cannot pass the whole.
func share(plan Plan, names []string, limits Limits) Choice {
	c := Choice{Names: []string{}, USD: map[string]float64{}, Max: limits.Max, Notes: []string{}}
	left := math.Max(0, limits.Max-limits.Spent)
	estimate := map[string]float64{}
	total := 0.0
	for _, p := range plan.Projects {
		if slices.Contains(names, p.Name) {
			estimate[p.Name] = p.Estimate
			total += p.Estimate
		}
	}
	var short, none []string
	sort.Strings(names)
	for _, p := range plan.Projects {
		if !slices.Contains(names, p.Name) {
			continue
		}
		usd := math.Floor(math.Min(mostExtract, left*estimate[p.Name]/total)*100) / 100
		if usd < LeastUSD {
			none = append(none, tool.Quoted(p.Name))
			continue
		}
		if usd < estimate[p.Name] {
			short = append(short, tool.Quoted(p.Name))
		}
		c.Names = append(c.Names, p.Name)
		c.USD[p.Name] = usd
	}
	if len(short) > 0 {
		c.Notes = append(c.Notes, "the limit is below the estimate for "+strings.Join(short, ", ")+": the extraction may stop before its end")
	}
	if len(none) > 0 {
		c.Notes = append(c.Notes, "the limit leaves nothing to extract "+strings.Join(none, ", ")+" with: it is only registered")
	}
	return c
}
