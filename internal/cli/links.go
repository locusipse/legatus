package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	repairWork  = "legatus/repair"
	catchUpWork = "legatus/catch-up"

	// The limits the workflows in workflows/ keep: the turns for one link or
	// one draft, what a turn may cost, and the least a turn is started with.
	turns    = 3
	turnUSD  = 1.0
	leastUSD = 0.05
)

type repairArgs struct {
	Project *string
	All     bool
	MaxCost *string
}

type catchUpArgs struct {
	Project *string
	MaxCost *string
}

// tools finds the programs the work on links asks. planar may be missing.
func tools() (links.Tools, error) {
	self, dir, err := locate()
	if err != nil {
		return links.Tools{}, err
	}
	forma, err := route.Find(dir, self, "forma")
	if err != nil {
		return links.Tools{}, &run.Error{Code: run.ExitNoTool, Message: err.Error()}
	}
	planar, err := route.Find(dir, self, "planar")
	if errors.Is(err, route.ErrNotFound) {
		planar, err = "", nil
	}
	return links.Tools{Forma: forma, Planar: planar, Home: dir}, err
}

// step runs one step of a run: the workflows call it, and no person does.
func (a *app) step(ctx context.Context, name string, in io.Reader) error {
	t, err := tools()
	if err != nil {
		return err
	}
	return t.Step(ctx, name, in, a.stdout)
}

// maxCost is the run's total, at most bound.
func maxCost(flag *string, bound float64) (float64, error) {
	if flag == nil {
		return bound, nil
	}
	return usd(*flag, bound)
}

// usd reads a --max-cost, and takes at most most of it.
func usd(flag string, most float64) (float64, error) {
	v, err := strconv.ParseFloat(flag, 64)
	if err != nil || math.IsNaN(v) || v < leastUSD {
		return 0, fmt.Errorf("%w: --max-cost takes US dollars, at least %.2f", errUsage, leastUSD)
	}
	return math.Min(v, most), nil
}

// needForma are commands of forma the work uses: an older forma refuses them.
var needForma = []run.Need{{Tool: "forma", Args: []string{"link", "list", "-h"}}}

// needChange is forma's commands that change a design whole or not at all.
var needChange = run.Need{Tool: "forma", Args: []string{"change", "apply", "-h"}}

// needRead is what is needed before links are looked at, which reads designs
// with forma's change commands.
var needRead = []run.Need{needForma[0], needChange}

// needLinks is what a workflow on links needs.
var needLinks = []run.Need{needForma[0], needChange, run.NeedsGrants}

// tellPutBack has the person told when forma, on its way to something else,
// puts back a change that was cut short.
func (a *app) tellPutBack(ctx context.Context) context.Context {
	var mu sync.Mutex
	said := map[string]bool{}
	return tool.Telling(ctx, func(line string) {
		mu.Lock()
		defer mu.Unlock()
		note, forma := strings.CutPrefix(line, "forma: ")
		if forma && strings.HasPrefix(note, "a change in ") && strings.Contains(note, " was cut short: ") && !said[note] {
			said[note] = true
			a.say("%s", note)
		}
	})
}

func (a *app) repair(ctx context.Context, args *repairArgs) error {
	ctx = a.tellPutBack(ctx)
	if args.All && args.Project != nil {
		return fmt.Errorf("%w: give a project or --all, not both", errUsage)
	}
	if _, err := maxCost(args.MaxCost, leastUSD); err != nil {
		return err
	}
	c, err := a.work()
	if err != nil {
		return err
	}
	if err := c.Check(ctx, needRead); err != nil {
		return err
	}
	t, err := tools()
	if err != nil {
		return err
	}
	var refs []string
	switch {
	case args.All:
		all, err := t.All(ctx)
		if err != nil {
			return err
		}
		for _, p := range all {
			refs = append(refs, p.ID)
		}
		if len(refs) == 0 {
			a.say("there is no project; nothing was changed")
			return nil
		}
	default:
		ref := ""
		if args.Project != nil {
			ref = *args.Project
		}
		p, err := t.Find(ctx, ref)
		if err != nil {
			return err
		}
		refs = []string{p.ID}
	}
	// A link that a killed step left half changed does not look broken.
	var sound []string
	for _, ref := range refs {
		note, err := t.Recover(ctx, ref)
		switch {
		case err != nil && len(refs) == 1:
			return err
		case err != nil:
			a.say("%v", err)
			continue
		case note != "":
			a.say("%s", note)
		}
		sound = append(sound, ref)
	}
	stuck := len(sound) < len(refs)
	broken, err := t.Broken(ctx, sound)
	if err != nil {
		return err
	}
	for _, n := range broken.Notes {
		a.say("%s", n)
	}
	where := strings.Join(broken.Names, ", ")
	if len(broken.Cards) == 0 {
		if stuck || broken.Found > 0 || len(broken.Notes) > 0 {
			return errors.New("nothing can be repaired now, and nothing was changed")
		}
		a.say("no link is broken in %s; nothing was changed", where)
		return nil
	}
	n := len(broken.Cards)
	bound := float64(n*turns) * turnUSD
	total, err := maxCost(args.MaxCost, bound)
	if err != nil {
		return err
	}
	a.say("%s to repair in %s", count(n, "broken link"), where)
	var projects, folders []string
	for _, card := range broken.Cards {
		if !slices.Contains(projects, card.Project.ID) {
			projects = append(projects, card.Project.ID)
			folders = append(folders, card.Project.Folder)
		}
	}
	slices.Sort(projects)
	// A repair commits in each.
	for _, folder := range folders {
		if err := tool.CanCommit(ctx, folder); err != nil {
			return err
		}
	}
	env, err := environment(ctx, c.Home, stepEnv, folders...)
	if err != nil {
		return err
	}
	return c.Start(ctx, run.Request{
		Workflow: repairWork,
		Work:     "repair:" + strings.Join(projects, ","),
		Input:    map[string]any{"projects": projects, "max_cost_usd": total, "env": env},
		Needs:    needLinks,
		Hosts:    []string{"claude"},
		Limit:    limit(n*turns, total),
		Covers:   projects,
	})
}

func (a *app) catchUp(ctx context.Context, args *catchUpArgs) error {
	ctx = a.tellPutBack(ctx)
	if _, err := maxCost(args.MaxCost, leastUSD); err != nil {
		return err
	}
	c, err := a.work()
	if err != nil {
		return err
	}
	if err := c.Check(ctx, needRead); err != nil {
		return err
	}
	t, err := tools()
	if err != nil {
		return err
	}
	ref := ""
	if args.Project != nil {
		ref = *args.Project
	}
	p, err := t.Find(ctx, ref)
	if err != nil {
		return err
	}
	// Before anything is called up to date: a killed step may have moved a
	// record without its fixes.
	note, err := t.Recover(ctx, p.ID)
	if err != nil {
		return err
	}
	if note != "" {
		a.say("%s", note)
	}
	behind, err := t.Behind(ctx, p.ID)
	if err != nil {
		return err
	}
	for _, n := range behind.Notes {
		a.say("%s", n)
	}
	if len(behind.Links) == 0 {
		if behind.Stuck > 0 {
			return errors.New("nothing can be brought forward now, and nothing was changed")
		}
		a.say("no pinned link of %s is behind; nothing was changed", behind.Project.Name)
		return nil
	}
	bound := 0.0
	if behind.Touched() {
		bound = turns * turnUSD
	}
	total, err := maxCost(args.MaxCost, max(bound, leastUSD))
	if err != nil {
		return err
	}
	a.say("%s of %s behind", count(len(behind.Links), "pinned link"), behind.Project.Name)
	var hosts []string
	most := ""
	if behind.Touched() {
		hosts = []string{"claude"}
		most = limit(turns, total)
	} else {
		total = 0
		a.say("no change reaches anything the project uses: no model is called")
	}
	// Bringing it forward commits there.
	if err := tool.CanCommit(ctx, behind.Project.Folder); err != nil {
		return err
	}
	env, err := environment(ctx, c.Home, stepEnv, behind.Project.Folder)
	if err != nil {
		return err
	}
	return c.Start(ctx, run.Request{
		Workflow: catchUpWork,
		Work:     "catch-up:" + behind.Project.ID,
		Input:    map[string]any{"project": behind.Project.ID, "max_cost_usd": total, "env": env},
		Needs:    needLinks,
		Hosts:    hosts,
		Limit:    most,
	})
}

// limit words the most a run can cost.
func limit(most int, total float64) string {
	return fmt.Sprintf("at most %d model turns, each at most $%.2f and 5 minutes, and $%.2f in all (--max-cost lowers it)", most, turnUSD, total)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// stepWords words the step of a run by the start of its key.
func stepWords(words map[string]string) func(string) string {
	return func(key string) string {
		for start, w := range words {
			if strings.HasPrefix(key, start) {
				return w
			}
		}
		return ""
	}
}
