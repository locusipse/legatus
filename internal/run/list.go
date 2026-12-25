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
			return Listing{}, fail(ExitOld, "the running Centurion daemon cannot list runs; run 'lgts stop centurion', then 'lgts update'")
		}
	}
	unknown := fail(ExitOld, "this Centurion answers in a way lgts does not know; run 'lgts update'")
	raw, err := dc.call(ctx, "bundle.list", map[string]any{}, nil)
	if err != nil {
		return Listing{}, err
	}
	var bundles struct {
		Bundles []struct {
			Name       string `json:"name"`
			Definition string `json:"definition_id"`
		} `json:"bundles"`
	}
	if json.Unmarshal(raw, &bundles) != nil || bundles.Bundles == nil {
		return Listing{}, unknown
	}
	names := map[string]string{}
	for _, b := range bundles.Bundles {
		// An older daemon gives no definition, and no run could be named.
		if b.Definition == "" {
			return Listing{}, unknown
		}
		names[b.Definition] = b.Name
	}
	var all []engineRun
	args := map[string]any{"status": "live", "limit": listPage}
	for {
		raw, err := dc.call(ctx, "run.list", args, nil)
		if err != nil {
			return Listing{}, err
		}
		var page struct {
			Runs []engineRun `json:"runs"`
			Next *string     `json:"next"`
		}
		if json.Unmarshal(raw, &page) != nil || page.Runs == nil {
			return Listing{}, unknown
		}
		all = append(all, page.Runs...)
		if page.Next == nil || *page.Next == args["after"] {
			break
		}
		args["after"] = *page.Next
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
	centurion, err := c.find("centurion")
	if err != nil {
		return Listing{}, err
	}
	out, err := c.command(ctx, centurion, "--database", d.database, "--daemon", "never", "--json", "run", "list")
	if err != nil {
		return Listing{}, fail(ExitFailed, "centurion run list failed: %v", err)
	}
	var all []engineRun
	// No run is [], so null is no list.
	if json.Unmarshal(out, &all) != nil || all == nil {
		return Listing{}, fail(ExitOld, "this Centurion answers in a way lgts does not know; run 'lgts update'")
	}
	recorded := c.recorded()
	return list(all, func(r engineRun) (string, bool) {
		name, ok := recorded[r.ID]
		return name, ok
	}), nil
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
