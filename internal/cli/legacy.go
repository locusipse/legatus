package cli

// For what an earlier lgs left open, and for one release only: remove this
// file after that release, with the steps in internal/links (step.go,
// repair.go, catchup.go) and internal/onboard that it calls. Their workflows
// are not shipped any more: Centurion keeps those an open run started with.
//
// Repair, catch-up and onboarding are Forma's now. A run that lgs started is
// still Legatus's: its steps are `lgs step`, the short name that started it
// comes back to it, and a plan of projects that was approved is carried out,
// which forma does not know of.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/onboard"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const onboardWork = "legatus/onboard"

// The most forma intake takes.
const mostIntakeUSD = 50.0

// step runs one step of a run: the workflows call it, and no person does.
func (a *app) step(ctx context.Context, name string, in io.Reader) error {
	t, err := tools()
	if err != nil {
		return err
	}
	return t.Step(ctx, name, in, a.stdout)
}

// leftOnLinks puts back a change to the project asked about that a step of an
// earlier lgs left half made, which forma does not read, and comes back to a
// run of work that is still open on it, or stops it. done is true when there is
// nothing for one forma to do.
func (a *app) leftOnLinks(ctx context.Context, t links.Tools, work string, s short) (done bool, err error) {
	if s.has("run") {
		return false, nil
	}
	c, err := a.work()
	if err != nil {
		return false, err
	}
	ctx = a.tellPutBack(ctx)
	all := s.has("all")
	var projects []links.Project
	switch {
	case all && s.has("stop"): // any run of the work
	case all:
		if projects, _, err = t.ListProjects(ctx); err != nil {
			return false, nil // forma says what is wrong
		}
	default:
		ref := s.given["project"]
		if ref == "" && len(s.words) > 0 {
			ref = s.words[0]
		}
		p, err := t.Find(ctx, ref)
		if err != nil {
			return false, nil // forma says what is wrong
		}
		projects = []links.Project{p}
	}
	of := func(ids []string) func(string, []string) bool {
		return func(of string, covers []string) bool {
			return slices.ContainsFunc(ids, func(id string) bool { return of == "catch-up:"+id || slices.Contains(covers, id) })
		}
	}
	var sound, stuck []string
	for _, p := range projects {
		if s.has("stop") { // nothing is put back to stop a run
			sound = append(sound, p.ID)
			continue
		}
		note, err := t.Recover(ctx, p.ID)
		switch {
		case err != nil && !all:
			return false, err
		case err != nil: // the others are repaired
			a.say("%v", err)
			stuck = append(stuck, tool.Quoted(p.Name))
			continue
		case note != "":
			a.say("%s", note)
		}
		sound = append(sound, p.ID)
	}
	if s.has("stop") {
		picks := of(sound)
		if all {
			picks = func(string, []string) bool { return true }
		}
		return a.stopLeft(ctx, c, work, picks)
	}
	var left error
	if len(stuck) > 0 {
		if s.has("max-cost") {
			return false, refused("repair", "%s cannot be put back, so the others are repaired one run each, and --max-cost would not hold over them together: leave it out, or give a project", strings.Join(stuck, ", "))
		}
		left = &run.Error{Code: run.ExitFailed, Message: fmt.Sprintf("%s was not repaired: a change to it cannot be put back", strings.Join(stuck, ", "))}
	}
	if c.Recorded(work) {
		joined, err := a.comeBack(ctx, c, work, s, of(sound))
		if err != nil {
			return false, err
		}
		if joined {
			if all {
				a.say("this came back to that run alone; run the command again for the other projects")
			}
			return true, left
		}
	}
	if left == nil {
		return false, nil
	}
	return true, errors.Join(a.repairEach(ctx, sound), left)
}

// repairEach runs forma repair on one project after another, where --all would
// take one that is left as it is.
func (a *app) repairEach(ctx context.Context, ids []string) error {
	forma, err := readyForma(ctx, []string{"repair"})
	if err != nil {
		return err
	}
	each, release := a.interrupts(forma)
	defer release()
	for _, id := range ids {
		// forma says why one did not end well; the command fails in any case.
		if _, err := each([]string{"repair", "--project", id}); err != nil {
			return err
		}
	}
	return nil
}

// comeBack joins the open run of work that of picks.
func (a *app) comeBack(ctx context.Context, c *run.Client, work string, s short, of func(string, []string) bool) (bool, error) {
	req, id, err := c.Open(ctx, work, of)
	if err != nil || id == "" {
		return false, err
	}
	a.say("this run was started before the update, and ends as it began")
	if s.has("max-cost") {
		a.say("it keeps the limit it was started with, whatever --max-cost says")
	}
	return c.Join(ctx, req)
}

// stopLeft stops the open runs of work that of picks, which forma does not know,
// and reports whether there was one.
func (a *app) stopLeft(ctx context.Context, c *run.Client, work string, of func(string, []string) bool) (bool, error) {
	seen := map[string]bool{}
	for c.Recorded(work) {
		req, id, err := c.Open(ctx, work, func(key string, covers []string) bool { return !seen[key] && of(key, covers) })
		if err != nil {
			return false, err
		}
		if id == "" {
			break
		}
		seen[req.Work] = true
		if err := c.Cancel(ctx, id); err != nil {
			return false, err
		}
	}
	if len(seen) > 0 {
		a.say("stopped the run that was started before the update; run this again to stop one that Forma started")
	}
	return len(seen) > 0, nil
}

// leftOnFolder comes back to an onboarding of folder that is still open, or
// stops it, and carries out what an approved plan left, which forma does not
// know of. done is true when there is nothing for forma to do now.
func (a *app) leftOnFolder(ctx context.Context, folder string, s short) (done bool, err error) {
	c, err := a.work()
	if err != nil {
		return false, err
	}
	of := func(of string, _ []string) bool { return of == "onboard:"+folder }
	if s.has("stop") {
		return a.stopLeft(ctx, c, onboardWork, of)
	}
	t, err := onboardTools()
	if err != nil {
		return false, err
	}
	before, err := t.Load(folder)
	if err != nil {
		return false, err
	}
	var asked *float64
	if s.has("max-cost") {
		v := math.Min(s.cost, onboard.MostMaxUSD)
		asked = &v
	}
	if c.Recorded(onboardWork) {
		joined, err := a.comeBack(ctx, c, onboardWork, s, of)
		if err != nil {
			return false, err
		}
		if joined {
			// The run may have been left before its end, or have made nothing.
			after, err := t.Load(folder)
			if err != nil || after.Applied == before.Applied {
				return true, err
			}
			return true, a.extract(ctx, t, folder, asked)
		}
	}
	pending := slices.ContainsFunc(before.Extract, func(e onboard.Extraction) bool { return e.State == onboard.Pending })
	unfinished := before.Asked != "" && !before.Done
	if !unfinished && !pending {
		return false, nil
	}
	if unfinished {
		// What is made is registered where lgs's planar keeps it.
		if err := usePlanar(ctx, t.Forma, t.Planar); err != nil {
			return false, err
		}
		a.say("carrying out the rest of the approved plan; a large one takes minutes")
		record, did, err := t.Finish(ctx, folder)
		if err != nil {
			return false, err
		}
		switch {
		case did && !record.Done:
			fmt.Fprintf(a.stdout, "Part of the approved plan still cannot be done:\n%s\n", record.Result.Lacking())
		case did:
			fmt.Fprintf(a.stdout, "What the approved plan still lacked was done:\n%s\n", record.Result.Summary(record.Choice))
		}
	}
	return false, a.extract(ctx, t, folder, asked)
}

func onboardTools() (onboard.Tools, error) {
	t, err := tools()
	return onboard.Tools{Forma: t.Forma, Planar: t.Planar, Home: t.Home}, err
}

func (a *app) onboardStep(ctx context.Context, name string) error {
	t, err := onboardTools()
	if err != nil {
		return err
	}
	if err := usePlanar(ctx, t.Forma, t.Planar); err != nil {
		return err
	}
	return t.Step(ctx, name, os.Stdin, a.stdout)
}

// extract starts the chosen extractions in this terminal, or says which
// commands start them. asked, when set, is the most they may cost together.
func (a *app) extract(ctx context.Context, t onboard.Tools, folder string, asked *float64) error {
	if asked != nil {
		said, err := t.Cap(ctx, folder, *asked)
		if err != nil {
			return err
		}
		for _, s := range said {
			fmt.Fprintln(a.stdout, s)
		}
	}
	record, err := t.Load(folder)
	if err != nil {
		return err
	}
	for _, e := range record.Extract {
		if e.State == onboard.Started {
			a.say("the extraction of %s was started before; to come back to it: lgs forma extract %s", tool.Quoted(e.Name), e.ID)
		}
	}
	var pending []onboard.Extraction
	for _, e := range record.Extract {
		switch {
		case e.State != onboard.Pending:
		case e.ID == "":
			a.say("%s stays chosen for extraction and is not made yet; 'lgs .' again makes it", tool.Quoted(e.Name))
		default:
			pending = append(pending, e)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	total := 0.0
	for _, e := range pending {
		total += e.USD
	}
	fmt.Fprintf(a.stdout, "Still to be extracted: %d, at most %.2f USD in all (--max-cost lowers it).\n", len(pending), total)
	if !onTerminal(a.stdout) {
		fmt.Fprintln(a.stdout, "To extract what was chosen, run each of these in a terminal:")
		for _, e := range pending {
			fmt.Fprintln(a.stdout, "  lgs forma "+strings.Join(e.Command(), " "))
		}
		return nil
	}
	forma, release := a.interrupts(t.Forma)
	defer release()
	failed, err := t.Extract(ctx, folder, func(args []string) (int, error) {
		code, err := forma(args)
		if errors.Is(err, errStopped) {
			err = fmt.Errorf("%w; 'lgs .' goes on with what is left", err)
		}
		return code, err
	}, a.say)
	if errors.Is(err, onboard.ErrExtracting) {
		// The other one joined the same run, or goes on with what it chose.
		a.say("%v", err)
		return nil
	}
	if err == nil && len(failed) > 0 {
		err = fmt.Errorf("%d extractions did not end well", len(failed))
	}
	return err
}
