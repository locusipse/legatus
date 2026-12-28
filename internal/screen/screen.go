// Package screen is what lgs alone shows on a terminal: the projects, the
// work that has not ended, the services and the install, and the other
// screens it opens. It holds nothing of its own: each section is what a
// tool's command or one of Legatus's says, read when the section is shown.
// Looking changes nothing; an action runs a program.
package screen

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sync"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

// The sections, each a view of the screen.
const (
	viewProjects = "projects"
	viewWork     = "work"
	viewServices = "services"
	viewInstall  = "install"
)

// How long a section waits for the tools it asks. The section of projects waits less: the screen draws nothing
// and takes no key until its first section has answered.
const (
	defaultWait = 5 * time.Second
	listSoon    = 3 * time.Second
)

// extraWait is how long a section waits for the names that only make it read
// better.
var extraWait = 2 * time.Second

// listWait is how long Forma has to list its projects, which takes longer the
// more there are. The read goes on when the section has stopped waiting.
var listWait = tool.CommandWait

// How much of a tool's text is shown on one line.
const (
	nameMax = 80
	pathMax = 300
	saidMax = 400
)

// Source is the screen's content and actions.
type Source struct {
	Home string // the Legatus home
	Self string // the running lgs, which the actions of Legatus's run
	// Runs reads the work that has not ended and starts no daemon;
	// StartDaemon starts one.
	Runs        func(context.Context) (run.Listing, error)
	StartDaemon func(context.Context) error
	// Left is what the latest build of each project left to the person in Forma,
	// by the project's ID. It starts no daemon, and may be nil.
	Left func(context.Context, []links.Project) (map[string][]string, error)
	// Services are those of this install; Unseen says what cannot be found.
	Services service.Set
	Unseen   string
	// Wait is how long a section waits for a tool; 0 means five seconds, and
	// three for the projects.
	Wait time.Duration

	mu      sync.Mutex
	details map[string]map[string]string // by view, then item
	names   map[string]string            // of the projects last listed, by ID
	left    map[string]left              // of the projects last listed, by ID
	listed  []links.Project              // what their section last got
	reading *listing                     // the read it has not got yet

	// The reads that outlive a load end with end.
	base  context.Context
	stop  context.CancelFunc
	reads sync.WaitGroup
}

var _ etui.BrowseSource = (*Source)(nil)

// Show shows the screen on the terminal until the person leaves.
func (s *Source) Show(ctx context.Context, in, out *os.File) error {
	defer s.end()
	return etui.Browse(ctx, s, etui.BrowseOptions{Title: "lgs", In: in, Out: out})
}

// Index implements etui.BrowseSource. It asks no tool.
func (s *Source) Index(context.Context) (etui.Index, error) {
	return etui.Index{
		Views: []etui.View{
			{ID: viewProjects, Title: "Projects"},
			{ID: viewWork, Title: "Work"},
			{ID: viewServices, Title: "Services"},
			{ID: viewInstall, Title: "Install"},
		},
		Actions: []etui.Action{{Key: "m", Label: "map of projects", Handover: s.openMap}},
	}, nil
}

// Items implements etui.BrowseSource. What cannot be read is one line of the
// section, so that the screen's actions stay.
func (s *Source) Items(ctx context.Context, view, _ string) ([]etui.Item, error) {
	wait := s.Wait
	if wait == 0 {
		wait = defaultWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	l := &lines{details: map[string]string{}}
	switch view {
	case viewProjects:
		s.projects(ctx, l)
	case viewWork:
		s.work(ctx, l)
	case viewServices:
		s.services(ctx, l)
	case viewInstall:
		s.install(l)
	default:
		return nil, fmt.Errorf("there is no view %q", view)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.details == nil {
		s.details = map[string]map[string]string{}
	}
	s.details[view] = l.details
	return l.items, nil
}

// Detail implements etui.BrowseSource.
func (s *Source) Detail(_ context.Context, view, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.details[view][id], nil
}

// lines are the items of a section as they are made.
type lines struct {
	items   []etui.Item
	details map[string]string
}

// add adds an item. One whose ID is taken is left out: the screen knows an
// item by it.
func (l *lines) add(item etui.Item, detail string) {
	if _, taken := l.details[item.ID]; taken {
		return
	}
	l.items = append(l.items, item)
	l.details[item.ID] = detail
}

// note is a line of the section that is about no item. No ID a tool gives
// starts with a colon (see safeID), so it takes none.
func (l *lines) note(id, title, detail string) {
	l.add(etui.Item{ID: ":" + id, Title: title}, detail)
}

// trouble says in one line why something cannot be shown.
func (l *lines) trouble(ctx context.Context, what string, err error) {
	said := err.Error()
	if ctx.Err() == context.DeadlineExceeded {
		said = "it did not answer in time; r tries again"
	}
	title := "cannot show " + what + ": " + tool.Line(said, saidMax)
	l.add(etui.Item{ID: ":trouble-" + what, Title: title, Status: "error", Tone: etui.Bad}, title)
}

// safeID is what an ID must be to be shown as one and given to a command: no
// word of a shell and no flag.
var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func (s *Source) find(name string) (string, error) { return route.Find(s.Home, s.Self, name) }
