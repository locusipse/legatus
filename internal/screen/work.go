package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	statusWaiting = "waiting"
	maxOn         = 5 // projects named for one run
)

// workInput is what of a run's input says what it works on.
type workInput struct {
	Project  string   `json:"project"`
	Projects []string `json:"projects"`
	Folder   string   `json:"folder"`
	Node     string   `json:"node"`
}

// work lists the runs that have not ended, those that wait for the person
// first.
func (s *Source) work(ctx context.Context, l *lines) {
	// The names of the projects are asked for meanwhile. Without an answer
	// those of the last list serve, and without one a run shows the
	// project's ID.
	asked := make(chan struct{})
	soon, cancel := context.WithTimeout(ctx, extraWait)
	defer cancel()
	go func() {
		defer close(asked)
		_, _, _ = s.projectList(soon)
	}()
	listing, err := s.Runs(ctx)
	<-asked
	s.mu.Lock()
	names := s.names
	s.mu.Unlock()
	if err != nil {
		l.trouble(ctx, "the work", err)
		return
	}
	now := time.Now()
	waiting := 0
	for _, r := range listing.Runs {
		if !r.Waiting {
			break
		}
		s.run(l, r, names, now)
		waiting++
	}
	if listing.UnnamedWaiting > 0 {
		s.unnamed(l, listing)
	}
	for _, r := range listing.Runs[waiting:] {
		s.run(l, r, names, now)
	}
	if listing.Unnamed > 0 && listing.UnnamedWaiting == 0 {
		s.unnamed(l, listing)
	}
	if len(listing.Runs) == 0 && listing.Unnamed == 0 {
		l.note("none", "Nothing is under way.",
			"Repair and catching up start from a project (p, u). From the command line:\n"+
				"  lgts .\n  lgts handoff <node> <project>")
	}
}

// unnamed stands for the runs that could not be named: with no daemon, those
// that only it can name; with one, those whose bundle it no longer lists.
func (s *Source) unnamed(l *lines, listing run.Listing) {
	if listing.Served {
		s.unlisted(l, listing)
		return
	}
	title := plural(listing.Unnamed, "more unfinished run", "more unfinished runs")
	item := etui.Item{ID: ":unnamed", Status: "stopped daemon"}
	if listing.UnnamedWaiting > 0 {
		title += fmt.Sprintf(", %d waiting for you", listing.UnnamedWaiting)
		item.Status, item.Tone = statusWaiting, etui.Attention
	}
	item.Title = title + ": s reads them"
	item.Actions = []etui.Action{{Key: "s", Label: "start the daemon",
		Confirm: "This starts Centurion's daemon, to read what these runs are. " +
			"It goes on with any work that was cut short, which may call models. It exits when idle.",
		Run: func(ctx context.Context) (string, error) {
			return "the daemon runs", s.StartDaemon(ctx)
		}}}
	l.add(item, title+".\n\nCenturion's daemon is not running, and only it says what these are.\n"+
		"s starts it. They may include work that is neither Legatus's nor Forma's.")
}

func (s *Source) unlisted(l *lines, listing run.Listing) {
	title := plural(listing.Unnamed, "unfinished run", "unfinished runs") + " of no listed bundle"
	item := etui.Item{ID: ":unnamed", Status: "unnamed"}
	if listing.UnnamedWaiting > 0 {
		title += fmt.Sprintf(", %d waiting for you", listing.UnnamedWaiting)
		item.Status, item.Tone = statusWaiting, etui.Attention
	}
	item.Title = title
	l.add(item, title+".\n\nCenturion's daemon lists no bundle for them (a retired one is not listed), so\n"+
		"they may be neither Legatus's nor Forma's. To see them, type:\n  lgts centurion run list")
}

func (s *Source) run(l *lines, r run.Listed, names map[string]string, now time.Time) {
	what := tool.Line(strings.Replace(r.Workflow, "/", " ", 1), nameMax)
	on := subject(r.Input, names)
	age := ago(now.Sub(r.Created))
	item := etui.Item{ID: r.ID, Status: "running"}
	switch {
	case r.Waiting:
		item.Status, item.Tone = statusWaiting, etui.Attention
	case r.Status == "paused" || r.Status == "suspended":
		item.Status = r.Status
	}
	id := r.ID
	if !safeID.MatchString(id) {
		id = ""
		item.ID = fmt.Sprintf(":run-%d", len(l.items))
	}
	item.Title = strings.Join([]string{what, on, age, id}, "  ")
	var d strings.Builder
	fmt.Fprintf(&d, "%s\nOn: %s\nStarted: %s ago\n", what, on, age)
	if r.Waiting {
		d.WriteString("It waits for you.\n")
	}
	if id != "" {
		fmt.Fprintf(&d, "Run: %s\n\no shows it, as: lgts follow %s\n", id, id)
		item.Actions = []etui.Action{{Key: "o", Label: "show", Handover: s.lgts("follow", id)}}
	}
	l.add(item, d.String())
}

// subject says what a run works on, by its input.
func subject(input json.RawMessage, names map[string]string) string {
	var in workInput
	// An input with another shape says nothing.
	_ = json.Unmarshal(input, &in)
	if in.Project != "" {
		in.Projects = append([]string{in.Project}, in.Projects...)
	}
	var on []string
	for i, id := range in.Projects {
		if i == maxOn {
			on = append(on, fmt.Sprintf("and %d more", len(in.Projects)-i))
			break
		}
		if name, ok := names[id]; ok {
			on = append(on, quoted(name))
		} else {
			on = append(on, quoted(id))
		}
	}
	out := strings.Join(on, ", ")
	if in.Node != "" {
		out += " node " + quoted(in.Node)
	}
	if in.Folder != "" {
		out = "the folder " + tool.Quoted(tool.Line(in.Folder, pathMax))
	}
	if out == "" {
		return "(not said)"
	}
	return out
}

// ago words an age by its largest unit.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
