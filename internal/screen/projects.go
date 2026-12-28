package screen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// howToMake says how a person gets a first project.
const howToMake = "To make one, type: lgs .\n" +
	"in a repository, or in a folder that holds repositories."

// projectList asks forma for its projects, and keeps their names.
func (s *Source) projectList(ctx context.Context) (list []links.Project, partial, err error) {
	forma, err := s.find("forma")
	if err != nil {
		return nil, nil, err
	}
	list, partial, err = links.Tools{Forma: forma, Home: s.Home}.ListProjects(ctx)
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	for _, p := range list {
		names[p.ID] = p.Name
	}
	decisions := s.decisions(ctx, forma, list)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names, s.left = names, decisions
	return list, partial, nil
}

// left is what the latest build of a project left to the person.
type left struct {
	open []string // the names in Forma of what is not decided
}

// decisions reads what is left of the builds that wait for the person. The list
// is as good without it, so what cannot be read in time is not said.
func (s *Source) decisions(ctx context.Context, forma string, list []links.Project) map[string]left {
	if s.Left == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, extraWait)
	defer cancel()
	of, err := s.Left(ctx, list)
	if err != nil {
		return nil
	}
	out := map[string]left{}
	for _, p := range list {
		names := of[p.ID]
		if len(names) == 0 {
			continue
		}
		asked, err := links.Tools{Forma: forma, Home: s.Home}.Asked(ctx, p)
		if err != nil {
			continue
		}
		l := left{}
		for _, a := range asked {
			if a.Waits() && slices.Contains(names, a.Name) {
				l.open = append(l.open, a.Name)
			}
		}
		out[p.ID] = l
	}
	return out
}

// listing is one read of the projects for their section. Its answer is set
// when done is closed.
type listing struct {
	done         chan struct{}
	list         []links.Project
	partial, err error
}

// readProjects gives the projects for their section. A read that takes long
// goes on: late says so, list is then what the section got before, and the next
// call takes the answer.
func (s *Source) readProjects(ctx context.Context) (list []links.Project, late bool, partial, err error) {
	wait := s.Wait
	if wait == 0 {
		wait = listSoon
	}
	s.mu.Lock()
	r := s.reading
	if r == nil {
		if s.base == nil {
			s.base, s.stop = context.WithCancel(context.Background())
		}
		r = &listing{done: make(chan struct{})}
		s.reading = r
		s.reads.Add(1)
		go s.list(s.base, r)
	}
	s.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-r.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-r.done:
	default:
		return s.listed, true, nil, nil
	}
	if s.reading == r {
		s.reading = nil
	}
	if r.err == nil {
		s.listed = r.list
	}
	return r.list, false, r.partial, r.err
}

func (s *Source) list(ctx context.Context, r *listing) {
	defer s.reads.Done()
	defer close(r.done)
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	r.list, r.partial, r.err = s.projectList(ctx)
	if r.err != nil && ctx.Err() == context.DeadlineExceeded {
		r.err = errors.New("it did not answer in time; r tries again")
	}
}

// forget drops a read that has not been taken: what is run next may change
// what it says, and a Ctrl-C there ends it.
func (s *Source) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reading = nil
}

// end stops the reads and waits for them.
func (s *Source) end() {
	s.mu.Lock()
	if s.stop != nil {
		s.stop()
		s.base, s.stop, s.reading = nil, nil, nil
	}
	s.mu.Unlock()
	s.reads.Wait()
}

// here is the ID of the listed project of the current directory, or "": the
// project whose folder holds it, else the one that has its repository. It is
// read from the paths of the list, because forma's own answer
// (`forma link list`) takes seconds longer than the list with many projects.
func here(ctx context.Context, list []links.Project) string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return ""
	}
	folders := map[string]string{} // ID by path, as the file system knows it
	repositories := map[string]string{}
	for _, p := range list {
		if real, err := filepath.EvalSymlinks(p.Folder); err == nil {
			folders[real] = p.ID
		}
		for _, r := range p.Repositories {
			if r.Path == "" {
				continue
			}
			if real, err := filepath.EvalSymlinks(r.Path); err == nil {
				repositories[real] = p.ID
			}
		}
	}
	for d := dir; ; d = filepath.Dir(d) {
		if id, ok := folders[d]; ok {
			return id
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	for _, root := range repositoryRoots(ctx, dir) {
		if id, ok := repositories[root]; ok {
			return id
		}
	}
	return ""
}

// repositoryRoots are the folders that the repository of dir may be recorded
// by: that of its working tree, which for a linked worktree is the main one,
// and then the folder git keeps it in, which is what a bare repository is.
func repositoryRoots(ctx context.Context, dir string) (roots []string) {
	out, err := tool.GitRead(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel")
	if err != nil {
		return nil
	}
	common, top, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if filepath.Base(common) == ".git" {
		top = filepath.Dir(common)
	}
	for _, path := range []string{top, common} {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			roots = append(roots, real)
		}
	}
	return roots
}

// projects lists forma's projects, that of the current directory first. What
// is wrong with the whole list is said on each project too: after a refresh the
// screen keeps its place, so a first line can be above the window.
func (s *Source) projects(ctx context.Context, l *lines) {
	list, late, partial, err := s.readProjects(ctx)
	var about string
	if late {
		said, detail := "Still reading the projects: r shows them", "Forma has not listed its projects yet."
		if len(list) > 0 {
			said, detail = "Still reading the projects: r shows the new list", "These are the projects as they were last read."
		}
		l.note("reading", said, detail+"\nr reads again.")
		if len(list) == 0 {
			return
		}
		about = "This is as it was last read, and may be old: r shows the new list."
	}
	if err != nil {
		l.trouble(ctx, "the projects", err)
		return
	}
	if partial != nil {
		l.trouble(ctx, "every project", partial)
		about = "The list is not whole: its first line says why."
	}
	if len(list) == 0 {
		if partial != nil {
			return // there is one, which cannot be read
		}
		l.note("none", "No projects yet: type lgs . to make one", howToMake)
		return
	}
	list = slices.Clone(list) // the order is changed
	current := here(ctx, list)
	if i := slices.IndexFunc(list, func(p links.Project) bool { return current != "" && p.ID == current }); i > 0 {
		p := list[i]
		list = slices.Insert(slices.Delete(list, i, i+1), 0, p)
	}
	for _, p := range list {
		s.project(l, p, current != "" && p.ID == current, late, about)
	}
}

// project adds one project. An old one is as the read before gave it; about is
// what its detail says first of the list, if anything.
func (s *Source) project(l *lines, p links.Project, here, old bool, about string) {
	name := quoted(p.Name)
	var repositories []string
	for _, r := range p.Repositories {
		repositories = append(repositories, quoted(r.Name))
	}
	item := etui.Item{ID: p.ID, Title: name + "  " + quotedPath(p.Folder)}
	if len(repositories) > 0 {
		item.Title = name + "  " + tool.Line(strings.Join(repositories, ", "), pathMax) + "  " + quotedPath(p.Folder)
	}
	var d strings.Builder
	if about != "" {
		d.WriteString(about + "\n\n")
	}
	fmt.Fprintf(&d, "Name: %s\n", name)
	if old {
		item.Status = "old"
	}
	if here {
		item.Status, item.Tone = "here", etui.Good
		if old {
			item.Status, item.Tone = "here, old", etui.Neutral
		}
		d.WriteString("It is the project of the current directory.\n")
	}
	s.mu.Lock()
	of, waits := s.left[p.ID]
	s.mu.Unlock()
	if waits {
		// The list has room for a few words, so they stand for "here", which the
		// detail says too.
		item.Status, item.Tone = "can go on", etui.Attention
		if n := len(of.open); n > 0 {
			item.Status = fmt.Sprintf("%d to decide", n)
			d.WriteString("Its last build waits for you to decide in Forma, which o opens. b says how to settle one that was answered without an option:\n")
			for _, name := range of.open {
				d.WriteString("  " + quoted(name) + "\n")
			}
		} else {
			d.WriteString("All that its last build left to you is decided: b goes on with it.\n")
		}
	}
	fmt.Fprintf(&d, "Folder: %s\nRepositories: %d\n", quotedPath(p.Folder), len(p.Repositories))
	for _, r := range p.Repositories {
		path := "not on this machine"
		if r.Path != "" {
			path = quotedPath(r.Path)
		}
		fmt.Fprintf(&d, "  %s  %s\n", quoted(r.Name), path)
	}
	if !safeID.MatchString(p.ID) {
		item.ID = fmt.Sprintf(":project-%d", len(l.items))
		d.WriteString("\nIts ID is not one lgs gives to a command.\n")
		l.add(item, d.String())
		return
	}
	id := p.ID
	fmt.Fprintf(&d, "ID: %s\n\no opens it in Forma.\np repairs its broken links: lgs repair %s\n"+
		"u brings its pinned links forward: lgs catch-up %s\n"+
		"b builds what of its design is not built and reviews the branch: lgs build %s\n\n"+
		"To build one node and what it requires, type:\n  lgs build <node> %s\n", id, id, id, id, id)
	legatus := func(key, label, command, what string) etui.Action {
		return etui.Action{Key: key, Label: label,
			Confirm: fmt.Sprintf("This runs: lgs %s %s\nfor the project %s. It may call a model, which costs money, "+
				"and %s.", command, id, name, what),
			Handover: s.lgs(command, id)}
	}
	item.Actions = []etui.Action{
		{Key: "o", Label: "open in Forma", Handover: s.openProject(id)},
		legatus("p", "repair links", "repair", "asks you before it changes a link"),
		legatus("u", "catch up", "catch-up", "asks you before it changes anything"),
		legatus("b", "build", "build", "asks you before it writes in a repository"),
	}
	l.add(item, d.String())
}

// quotedPath is a path in quotes, as a name is: it may hold spaces and words.
func quotedPath(path string) string { return strconv.Quote(tool.Line(path, pathMax)) }

// quoted is a name in quotes, so that it cannot pass for what the screen says.
func quoted(name string) string { return tool.Quoted(tool.Line(name, nameMax)) }
