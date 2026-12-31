package run

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/service"
)

// Listing is the work that has not ended.
type Listing struct {
	// Runs are those of Legatus's and Forma's workflows that could be named:
	// those that wait for the person first, then the newest first.
	Runs []Listed
	// Unnamed counts the unfinished runs whose workflow could not be read;
	// UnnamedWaiting those of them that wait for the person.
	Unnamed, UnnamedWaiting int
	// Served says that a daemon answered. Without one only the runs this
	// home recorded can be named.
	Served bool
}

// Listed is one run.
type Listed struct {
	ID       string
	Workflow string // such as legatus/repair
	Input    json.RawMessage
	Status   string
	Waiting  bool // it, or a run it started, waits for the person
	Created  time.Time
}

// listedPrefixes are the workflows whose runs are listed.
var listedPrefixes = []string{"legatus/", "forma/"}

// listOps are what reading the list from a daemon relies on.
var listOps = []string{"run.list", "bundle.list"}

const (
	waitingStatus = "waiting_user"
	listPage      = 1000
)

// engineRun is a run as run.list and `centurion run list --json` give it.
type engineRun struct {
	ID         string          `json:"id"`
	Definition string          `json:"definition_id"`
	Root       string          `json:"root_run_id"`
	Status     string          `json:"status"`
	Input      json.RawMessage `json:"input"`
	Result     json.RawMessage `json:"result"`
	Created    time.Time       `json:"created_at"`
}

// Runs lists the work that has not ended. It starts no daemon and changes
// nothing: it asks a daemon that serves; else, when there is a database, the
// centurion command reads it.
func (c *Client) Runs(ctx context.Context) (Listing, error) {
	d, err := c.daemon()
	if err != nil {
		return Listing{}, err
	}
	if _, err := os.Stat(d.database); errors.Is(err, fs.ErrNotExist) {
		return Listing{}, nil // nothing was ever run
	}
	dc, err := dial(ctx, d.socket(), d.client)
	if err != nil {
		if ctx.Err() != nil {
			return Listing{}, ctx.Err()
		}
		return c.unserved(ctx, d)
	}
	defer dc.Close()
	for _, op := range listOps {
		if !slices.Contains(dc.ops, op) {
			return Listing{}, fail(ExitOld, "the running Centurion daemon cannot list runs; run 'lgs stop centurion', then 'lgs update'")
		}
	}
	names, err := definitions(ctx, dc)
	if err != nil {
		return Listing{}, err
	}
	var all []engineRun
	args := map[string]any{"status": "live", "limit": listPage}
	for {
		runs, next, err := page(ctx, dc, args)
		if err != nil {
			return Listing{}, err
		}
		all = append(all, runs...)
		if next == nil || *next == args["after"] {
			break
		}
		args["after"] = *next
	}
	// A retired bundle is not listed: the home's records may still name its
	// runs.
	recorded := c.recorded()
	l := list(all, func(r engineRun) (string, bool) {
		if name, ok := names[r.Definition]; ok {
			return name, true
		}
		name, ok := recorded[r.ID]
		return name, ok
	})
	l.Served = true
	return l, nil
}

// recorded is the workflow of each run this home recorded.
func (c *Client) recorded() map[string]string {
	out := map[string]string{}
	for _, r := range c.records() {
		out[r.Run] = r.Workflow
	}
	return out
}

// unserved reads the runs with the centurion command, which names no
// workflow: only those the Legatus home recorded are named.
func (c *Client) unserved(ctx context.Context, d *daemon) (Listing, error) {
	all, err := c.unservedRuns(ctx, d)
	if err != nil {
		return Listing{}, err
	}
	recorded := c.recorded()
	return list(all, func(r engineRun) (string, bool) {
		name, ok := recorded[r.ID]
		return name, ok
	}), nil
}

// unservedRuns has the centurion command read the runs, with flags of its list.
func (c *Client) unservedRuns(ctx context.Context, d *daemon, flags ...string) ([]engineRun, error) {
	centurion, err := c.find("centurion")
	if err != nil {
		return nil, err
	}
	out, err := c.command(ctx, centurion, append([]string{"--database", d.database, "--daemon", "never", "--json", "run", "list"}, flags...)...)
	// A Centurion that reads nothing of a database it has not written to yet.
	if err != nil && strings.Contains(err.Error(), "older_database") {
		return nil, fail(ExitFailed, "the runs cannot be listed yet: Centurion's database was last written by an earlier Centurion. "+
			"Starting work with lgs brings it up to date, as does 'lgs centurion db migrate' (first 'lgs centurion db backup', to be able to go back)")
	}
	if err != nil {
		return nil, fail(ExitFailed, "centurion run list failed: %v", err)
	}
	var all []engineRun
	// No run is [], so null is no list.
	if json.Unmarshal(out, &all) != nil || all == nil {
		return nil, fail(ExitOld, "this Centurion answers in a way lgs does not know; run 'lgs update'")
	}
	return all, nil
}

// list makes the listing of the runs: one line for a run and all it started.
// name gives a run's workflow, and false when it cannot be read.
func list(all []engineRun, name func(engineRun) (string, bool)) Listing {
	waiting := map[string]bool{}
	for _, r := range all {
		if r.Status == waitingStatus {
			waiting[r.Root] = true
		}
	}
	var l Listing
	for _, r := range all {
		if r.Root != "" && r.Root != r.ID {
			continue
		}
		workflow, known := name(r)
		ours := slices.ContainsFunc(listedPrefixes, func(p string) bool { return strings.HasPrefix(workflow, p) })
		switch {
		case known && ours:
			l.Runs = append(l.Runs, Listed{ID: r.ID, Workflow: workflow, Input: r.Input,
				Status: r.Status, Waiting: waiting[r.ID], Created: r.Created})
		case !known:
			l.Unnamed++
			if waiting[r.ID] {
				l.UnnamedWaiting++
			}
		}
	}
	slices.SortStableFunc(l.Runs, func(a, b Listed) int {
		if a.Waiting != b.Waiting {
			if a.Waiting {
				return -1
			}
			return 1
		}
		return b.Created.Compare(a.Created)
	})
	return l
}

// Latest gives the result of each completed run of a workflow, the newest
// first, until found says that it was the one. It starts no daemon: with none
// running, the runs this home recorded are read.
func (c *Client) Latest(ctx context.Context, workflow string, found func(result json.RawMessage) bool) error {
	d, err := c.daemon()
	if err != nil {
		return err
	}
	if _, err := os.Stat(d.database); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if dc, err := dial(ctx, d.socket(), d.client); err == nil {
		dc.Close()
		return c.Completed(ctx, workflow, found)
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	all, err := c.unservedRuns(ctx, d, "--all")
	if err != nil {
		return err
	}
	slices.SortStableFunc(all, func(a, b engineRun) int { return b.Created.Compare(a.Created) })
	recorded := c.recorded()
	for _, r := range all {
		if r.Status == "completed" && recorded[r.ID] == workflow && found(r.Result) {
			return nil
		}
	}
	return nil
}

// completedPage is how many ended runs are asked for at once: each comes with
// its input and result, and an answer is one frame.
const completedPage = 50

// Completed gives the result of each completed run of a workflow, as the run
// has it, the newest first, until found says that it was the one. Where
// nothing was ever run it starts no daemon.
func (c *Client) Completed(ctx context.Context, workflow string, found func(result json.RawMessage) bool) error {
	d, err := c.daemon()
	if err != nil {
		return err
	}
	dc, err := dial(ctx, d.socket(), d.client)
	if err != nil {
		if _, serr := os.Stat(d.database); errors.Is(serr, fs.ErrNotExist) {
			return nil
		}
		if dc, err = d.connect(ctx); err != nil {
			return err
		}
	}
	defer dc.Close()
	for _, op := range listOps {
		if !slices.Contains(dc.ops, op) {
			return fail(ExitOld, "the running Centurion daemon cannot list runs; run 'lgs stop centurion', then 'lgs update'")
		}
	}
	names, err := definitions(ctx, dc)
	if err != nil {
		return err
	}
	args := map[string]any{"status": "completed", "limit": completedPage}
	for {
		runs, next, err := page(ctx, dc, args)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if names[r.Definition] == workflow && found(r.Result) {
				return nil
			}
		}
		if next == nil || *next == args["after"] {
			return nil
		}
		args["after"] = *next
	}
}

var errUnknown = fail(ExitOld, "this Centurion answers in a way lgs does not know; run 'lgs update'")

// definitions names the workflow of each definition that bundle.list gives.
func definitions(ctx context.Context, dc *conn) (map[string]string, error) {
	raw, err := dc.call(ctx, "bundle.list", map[string]any{}, nil)
	if err != nil {
		return nil, err
	}
	var bundles struct {
		Bundles []struct {
			Name       string `json:"name"`
			Definition string `json:"definition_id"`
		} `json:"bundles"`
	}
	if json.Unmarshal(raw, &bundles) != nil || bundles.Bundles == nil {
		return nil, errUnknown
	}
	names := map[string]string{}
	for _, b := range bundles.Bundles {
		// An older daemon gives no definition, and no run could be named.
		if b.Definition == "" {
			return nil, errUnknown
		}
		names[b.Definition] = b.Name
	}
	return names, nil
}

// page is one page of run.list, and the cursor of the next.
func page(ctx context.Context, dc *conn, args map[string]any) ([]engineRun, *string, error) {
	raw, err := dc.call(ctx, "run.list", args, nil)
	if err != nil {
		return nil, nil, err
	}
	var p struct {
		Runs []engineRun `json:"runs"`
		Next *string     `json:"next"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Runs == nil {
		return nil, nil, errUnknown
	}
	return p.Runs, p.Next, nil
}

// Unfinished asks the daemon that serves database for the runs that have not
// ended, of the person at this terminal. It asks a daemon of any version that
// lists runs, and starts none.
func Unfinished(ctx context.Context, database string) ([]service.Run, error) {
	dc, err := dial(ctx, (&daemon{database: database}).socket(), "lgs")
	if err != nil {
		return nil, err
	}
	defer dc.Close()
	if !slices.Contains(dc.ops, "run.list") {
		return nil, errors.New("it cannot list runs")
	}
	out := []service.Run{}
	args := map[string]any{"status": "live", "limit": listPage}
	for {
		runs, next, err := page(ctx, dc, args)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			out = append(out, service.Run{ID: r.ID, Status: r.Status})
		}
		if next == nil || *next == args["after"] {
			return out, nil
		}
		args["after"] = *next
	}
}

// StartDaemon starts Centurion's daemon when none serves. A daemon goes on
// with work that was cut short, so only a person asks for this.
func (c *Client) StartDaemon(ctx context.Context) error {
	d, err := c.daemon()
	if err != nil {
		return err
	}
	dc, err := d.connect(ctx)
	if err != nil {
		return err
	}
	return dc.Close()
}
