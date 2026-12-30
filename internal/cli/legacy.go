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
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/onboard"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const onboardWork = "legatus/onboard"

// onboardEnv is what the steps of an onboarding are run with: the workflow's
// grant allows these names.
var onboardEnv = append(append([]string{}, stepEnv...), "FORMA_PLANAR")

// step runs one step of a run: the workflows call it, and no person does.
func (a *app) step(ctx context.Context, name string, in io.Reader) error {
	t, err := tools()
	if err != nil {
		return err
	}
	return t.Step(ctx, name, in, a.stdout)
}

// leftOnLinks puts back a change to a project that a step of an earlier lgs
// left half made, which forma does not read, and comes back to a run of work
// that is still open on the project. done is true when it did.
func (a *app) leftOnLinks(ctx context.Context, t links.Tools, work string, s short) (done bool, err error) {
	ctx = a.tellPutBack(ctx)
	notes, err := t.RecoverAll(ctx)
	for _, n := range notes {
		a.say("%s", n)
	}
	if err != nil || s.has("run") {
		return false, err
	}
	c, err := a.work()
	if err != nil || !c.Recorded(work) {
		return false, err
	}
	var ids []string
	if s.has("all") {
		all, _, err := t.ListProjects(ctx)
		if err != nil {
			return false, nil // forma says what is wrong
		}
		for _, p := range all {
			ids = append(ids, p.ID)
		}
	} else {
		ref := s.given["project"]
		if ref == "" && len(s.words) > 0 {
			ref = s.words[0]
		}
		p, err := t.Find(ctx, ref)
		if err != nil {
			return false, nil // forma says what is wrong
		}
		ids = []string{p.ID}
	}
	return a.comeBack(ctx, c, work, s, func(of string, covers []string) bool {
		return slices.ContainsFunc(ids, func(id string) bool { return of == "catch-up:"+id || slices.Contains(covers, id) })
	})
}

// comeBack joins the open run of work that of picks. --stop is forma's, which
// does not know the run, so how to stop it is said.
func (a *app) comeBack(ctx context.Context, c *run.Client, work string, s short, of func(string, []string) bool) (bool, error) {
	req, id, err := c.Open(ctx, work, of)
	if err != nil || id == "" {
		return false, err
	}
	if s.has("stop") {
		a.say("a run that an earlier lgs started is still open: 'lgs follow --stop %s' stops it", id)
		return false, nil
	}
	a.say("this run was started before the update, and ends as it began")
	return c.Join(ctx, req)
}

// leftOnFolder comes back to an onboarding of folder that is still open, and
// carries out what an approved plan left, which forma does not know of. done is
// true when there is nothing for forma to do now.
func (a *app) leftOnFolder(ctx context.Context, folder string, s short) (done bool, err error) {
	if s.has("run") {
		return false, nil
	}
	t, err := onboardTools()
	if err != nil {
		return false, err
	}
	before, err := t.Load(folder)
	if err != nil {
		return false, err
	}
	c, err := a.work()
	if err != nil {
		return false, err
	}
	var asked *float64
	if v, err := strconv.ParseFloat(s.given["max-cost"], 64); err == nil && !math.IsNaN(v) && v >= leastUSD {
		v = math.Min(v, onboard.MostMaxUSD)
		asked = &v
	}
	if c.Recorded(onboardWork) {
		joined, err := a.comeBack(ctx, c, onboardWork, s, func(of string, _ []string) bool { return of == "onboard:"+folder })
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
	if s.has("stop") || !unfinished && !pending {
		return false, nil
	}
	if unfinished {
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
