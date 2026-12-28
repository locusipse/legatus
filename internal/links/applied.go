package links

// Centurion repeats a step when its daemon died while the step ran, though
// the first may have finished its change. What was applied is written down,
// so that the same change asked again is answered as done.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/locusipse/legatus/internal/atomicfile"
)

// done is what an applied change left behind.
type done struct {
	Commit string `json:"commit"` // HEAD of the changed project after it
	// Removed are the links the change took away, Moved the records it wrote.
	Removed []linked `json:"removed,omitempty"`
	Moved   []linked `json:"moved,omitempty"`
	// Nodes are others that it edits.
	Nodes []string `json:"nodes,omitempty"`
}

type linked struct {
	Node   string `json:"node"`
	Other  string `json:"other_project"`
	Item   string `json:"item"`
	Commit string `json:"commit,omitempty"`
}

// The folder is below work/, whose files are the records of runs.
func (t Tools) doneFile(asked string) string {
	return filepath.Join(t.Home, "work", "applied", asked+".json")
}

// remember writes down that the change asked for is made in p. A change that
// cannot be written down is still made: a repeated step then finds it stale.
func (t Tools) remember(ctx context.Context, p Project, asked any, d done) {
	var err error
	if d.Commit, err = head(ctx, p); err != nil {
		return
	}
	data, err := json.Marshal(d)
	if err != nil {
		return
	}
	file := t.doneFile(digest(asked))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err == nil {
		_ = atomicfile.Write(file, data, 0o600)
	}
}

// made reports whether the change asked for was applied to the project ref and
// is still there: its commit is in the history and its links are as it left
// them.
func (t Tools) made(ctx context.Context, ref string, asked any) bool {
	var d done
	data, err := os.ReadFile(t.doneFile(digest(asked)))
	if err != nil || json.Unmarshal(data, &d) != nil {
		return false
	}
	r, err := t.links(ctx, ref)
	if err != nil {
		return false
	}
	p, err := t.project(ctx, r.Project)
	if err != nil {
		return false
	}
	if _, err := git(ctx, p.Folder, "merge-base", "--is-ancestor", d.Commit, "HEAD"); err != nil {
		return false
	}
	find := func(x linked) (Link, bool) {
		i := slices.IndexFunc(r.Links, func(l Link) bool { return l.Node == x.Node && l.Other == x.Other && l.Item == x.Item })
		if i < 0 {
			return Link{}, false
		}
		return r.Links[i], true
	}
	for _, x := range d.Removed {
		if _, there := find(x); there {
			return false
		}
	}
	for _, x := range d.Moved {
		if l, there := find(x); !there || l.Checked.Commit != x.Commit {
			return false
		}
	}
	return true
}
