package cli

// `lgs .` opens the project of a repository, through forma, and in a folder
// of repositories makes projects of them.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/config"
	"github.com/locusipse/legatus/internal/onboard"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	onboardWork = "legatus/onboard"
	// judgeTurns is how many proposals the workflow asks a model for at most,
	// each at most turnUSD.
	judgeTurns = 3
)

// onboardEnv is what the steps of an onboarding are run with: the workflow's
// grant allows these names.
var onboardEnv = append(append([]string{}, stepEnv...), "FORMA_PLANAR")

// needOnboard are forma's commands that the work uses.
var needOnboard = []run.Need{
	{Tool: "forma", Args: []string{"project", "list", "-h"}},
	{Tool: "forma", Args: []string{"drop", "-h"}},
	{Tool: "forma", Args: []string{"extract", "-h"}},
	run.NeedsManifests,
}

type onboardArgs struct{ MaxCost *string }

func onboardTools() (onboard.Tools, error) {
	t, err := tools()
	return onboard.Tools{Forma: t.Forma, Planar: t.Planar, Home: t.Home}, err
}

func (a *app) onboardStep(ctx context.Context, name string) error {
	t, err := onboardTools()
	if err != nil {
		return err
	}
	// forma keeps planar's registry, and may not find planar on the PATH of a
	// run.
	if _, set := os.LookupEnv("FORMA_PLANAR"); !set && t.Planar != "" && !saysPlanar(ctx, t.Forma) {
		if err := os.Setenv("FORMA_PLANAR", t.Planar); err != nil {
			return err
		}
	}
	return t.Step(ctx, name, os.Stdin, a.stdout)
}

// saysPlanar reports whether forma's settings file says which planar it uses,
// or none: the variable would override it. A forma without config has no such
// setting. A forma that cannot read its file uses no planar, and is left to it.
func saysPlanar(ctx context.Context, forma string) bool {
	var listing config.Listing
	if err := ask(ctx, forma, "list", &listing); err != nil {
		return !errors.Is(err, errNoConfig)
	}
	return slices.ContainsFunc(listing.Settings, func(e config.Entry) bool { return e.Name == "planar" && e.Source == "file" })
}

func (a *app) here(ctx context.Context, args *onboardArgs) error {
	limit, err := totalCost(args.MaxCost)
	if err != nil {
		return err
	}
	// asked is the limit when --max-cost gave it: it also holds what an
	// earlier run chose and has not started.
	var asked *float64
	if args.MaxCost != nil {
		asked = &limit
	}
	folder, err := os.Getwd()
	if err == nil {
		folder, err = filepath.EvalSymlinks(folder)
	}
	if err != nil {
		return fmt.Errorf("find the current folder: %w", err)
	}
	if onboard.Inside(ctx, folder) {
		return a.open(ctx, folder)
	}
	found, err := onboard.Find(ctx, folder)
	if err != nil {
		return err
	}
	if len(found.Repositories) == 0 {
		for _, s := range found.Skipped {
			a.say("%s", s)
		}
		return errors.New("there is nothing to open: this folder is in no Git repository and holds none that lgs looks at. " +
			"Run 'lgs .' inside a repository, or in a folder that holds repositories")
	}
	t, err := onboardTools()
	if err != nil {
		return err
	}
	c, err := a.work()
	if err != nil {
		return err
	}
	if err := c.Check(ctx, needOnboard); err != nil {
		return err
	}
	facts, err := t.Facts(ctx, folder)
	if err != nil {
		return err
	}
	before, err := t.Load(folder)
	if err != nil {
		return err
	}
	req := run.Request{
		Workflow: onboardWork,
		Work:     "onboard:" + folder,
		Needs:    needOnboard,
		Hosts:    []string{"claude"},
		Limit: fmt.Sprintf("at most %d model turns to propose projects, each at most $%.2f, and $%.2f in all with the extractions you choose (--max-cost sets it)",
			judgeTurns, math.Min(turnUSD, limit), limit),
		Covers: []string{folder},
	}
	if fresh, _ := facts.New(); len(fresh) > 0 {
		// A run that is open is joined: it pays for nothing new.
		joined, err := c.Join(ctx, req)
		if err != nil {
			return err
		}
		if !joined {
			// Before anything is proposed: Forma extracts what a plan names, and
			// the proposal is paid for.
			if err := c.FormaWorkflows(ctx); err != nil {
				return err
			}
			// A new project is a new repository that is committed in.
			if err := tool.CanCommit(ctx, "/"); err != nil {
				return err
			}
			// A repository may join any project there is.
			var folders []string
			for _, p := range facts.Projects {
				folders = append(folders, p.Folder)
			}
			env, err := environment(ctx, t.Home, onboardEnv, folders...)
			if err != nil {
				return err
			}
			req.Input = map[string]any{"folder": folder, "max_cost_usd": limit, "env": env}
			if err := c.Start(ctx, req); err != nil {
				return err
			}
		}
	} else {
		// A run may still be carrying out the plan: it is joined. Doing the
		// rest here would make it wait past its time limit.
		joined := false
		if before.Asked != "" && !before.Done {
			if joined, err = c.Join(ctx, req); err != nil {
				return err
			}
		}
		if !joined {
			return a.onboarded(ctx, t, facts, asked)
		}
	}
	// The run may have been left before its end, or have made nothing.
	after, err := t.Load(folder)
	if err != nil || after.Applied == before.Applied {
		return err
	}
	return a.extract(ctx, t, folder, asked)
}

// totalCost is the limit on all that `lgs .` spends.
func totalCost(flag *string) (float64, error) {
	if flag == nil {
		return configured(config.HereMaxCost, onboard.DefaultMaxUSD)
	}
	return usd(*flag, onboard.MostMaxUSD)
}

// open is `lgs .` inside a repository: forma . does it.
func (a *app) open(ctx context.Context, folder string) error {
	self, dir, err := locate()
	if err != nil {
		return err
	}
	forma, err := route.Find(dir, self, "forma")
	if errors.Is(err, route.ErrNotFound) {
		return &run.Error{Code: ExitNoTool, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if onboard.Top(ctx, folder) {
		found, err := onboard.Find(ctx, folder)
		if err != nil {
			return err
		}
		if n := len(found.Repositories); n > 0 {
			var names []string
			for _, name := range found.Repositories[:min(n, 5)] {
				names = append(names, tool.Quoted(name))
			}
			more := ""
			if n > 5 {
				more = fmt.Sprintf(" and %d more", n-5)
			}
			a.say("this folder is a repository that holds others (%s%s): this opens its own project, and they are not looked at. "+
				"To make projects of them, run 'lgs .' in a folder that is in no repository", strings.Join(names, ", "), more)
		}
	}
	return route.Exec(forma, "forma", []string{"."})
}

// onboarded is `lgs .` where every repository is in a project: no run is
// started. What an approved plan left undone is done.
func (a *app) onboarded(ctx context.Context, t onboard.Tools, facts *onboard.Facts, asked *float64) error {
	if before, err := t.Load(facts.Folder); err == nil && before.Asked != "" && !before.Done {
		a.say("carrying out the rest of the approved plan; a large one takes minutes")
	}
	record, did, err := t.Finish(ctx, facts.Folder)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "Every repository in %s is already in a project; no model is called.\n", tool.Quoted(facts.Folder))
	in := map[string][]string{}
	var order []string
	for _, r := range facts.Repositories {
		name := r.Held.Name
		if in[name] == nil {
			order = append(order, name)
		}
		in[name] = append(in[name], tool.Quoted(r.Path))
	}
	for _, name := range order {
		fmt.Fprintf(a.stdout, "%s: %s\n", tool.Quoted(name), strings.Join(in[name], ", "))
	}
	for _, s := range facts.Skipped {
		fmt.Fprintln(a.stdout, s)
	}
	switch {
	case did && !record.Done:
		fmt.Fprintf(a.stdout, "Part of the approved plan still cannot be done:\n%s\n", record.Result.Lacking())
	case did:
		fmt.Fprintf(a.stdout, "What the approved plan still lacked was done:\n%s\n", record.Result.Summary(record.Choice))
	}
	return a.extract(ctx, t, facts.Folder, asked)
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
