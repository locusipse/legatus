package install

// Before an update or a going back changes anything, the Centurion it brings is
// asked what of the installed workflows it would not run: it reads them and
// changes nothing. A person's workflow that would stop, one that could not be
// checked, and a check that could not be made are for the person to decide on.
// Nothing holds an update up for good: the person can always go on.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/tool"
)

// checkFormat is the form of `centurion workflow check --json` that lgs reads.
const checkFormat = "centurion.workflow-check.v1"

// checkWait is how long a check may take: it copies the database.
const checkWait = 5 * time.Minute

// The most of one text of the check that is said, and the most lines of each
// part.
const (
	saidBytes = 400
	saidLines = 40
)

// ErrNotGoneOn means an update was not made because of what it would stop.
var ErrNotGoneOn = errors.New("nothing was changed")

type finding struct {
	Finding string
	Tool    string
	Before  string
	Stops   bool
	What    string
}

type checkedWorkflow struct {
	Name     string
	Version  int
	Folder   string
	Verdict  string
	Why      string
	Findings []finding
	Waiting  []struct{ Run, Status string } `json:"waiting_runs"`
}

type checkAnswer struct {
	Format    string
	Workflows []checkedWorkflow
	Unread    []struct{ Folder, Why string }
	Installed *struct {
		State, Why string
		Workflows  []checkedWorkflow
	}
}

// A report is what is said of a check. ask is true when a person has to decide.
type report struct {
	lines []string
	ask   bool
}

// toolsChange says whether release m brings another Centurion than the
// installed one, and so what has to be checked before.
func (in *Installer) toolsChange(old manifest.Manifest, m release.Manifest) bool {
	now := installedCenturionOf(old)
	return now != "" && old.Release != m.Release && now != centurionOf(m, in.Platform)
}

// askTools fetches the Centurion of release m, has it check what is installed,
// says what it found, and returns nil when the install may go on.
func (in *Installer) askTools(ctx context.Context, m release.Manifest, tmp string) error {
	r, err := in.checkTools(ctx, m, tmp)
	if err != nil {
		r = report{ask: true, lines: []string{fmt.Sprintf("could not check the installed workflows with the Centurion of release %s: %s. What would stop working is not known", m.Release, tool.Line(err.Error(), saidBytes))}}
	}
	for _, line := range r.lines {
		in.say("%s", line)
	}
	switch {
	case !r.ask:
		return nil
	case in.GoOn:
		in.say("going on, as --go-on says")
		return nil
	case in.Ask != nil && in.Ask():
		return nil
	case in.Ask != nil:
		return fmt.Errorf("release %s was not installed: %w", m.Release, ErrNotGoneOn)
	}
	return fmt.Errorf("release %s was not installed: %w. To install it all the same, run this again with --go-on", m.Release, ErrNotGoneOn)
}

// checkTools runs `workflow check --installed --configured` of the Centurion of
// release m over this home.
func (in *Installer) checkTools(ctx context.Context, m release.Manifest, tmp string) (report, error) {
	assets, err := m.For(in.Platform)
	if err != nil {
		return report{}, err
	}
	i := slices.IndexFunc(assets, func(a release.Asset) bool { return a.Component == "centurion" })
	if i < 0 {
		return report{}, errors.New("the release has no Centurion")
	}
	// The unpacked release, when it is kept and unchanged, else a download.
	stamp, err := json.Marshal(m)
	if err != nil {
		return report{}, err
	}
	kept := in.path("versions", m.Release)
	cached, err := in.cached(kept, stamp)
	if err != nil {
		return report{}, err
	}
	dir := filepath.Join(kept, "centurion")
	if !cached {
		dl := filepath.Join(tmp, "download")
		if err := os.MkdirAll(dl, 0o755); err != nil {
			return report{}, err
		}
		if dir, err = os.MkdirTemp(tmp, "new-centurion-"); err != nil {
			return report{}, err
		}
		if err := in.fetchAsset(ctx, assets[i], dl, dir); err != nil {
			return report{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "bin", "centurion"), "--json", "workflow", "check", "--installed", "--configured")
	cmd.WaitDelay = time.Second
	cmd.Env = in.centurionEnv()
	// The database that daemons of this install open.
	if db := os.Getenv("CENTURION_DATABASE"); db != "" {
		cmd.Env = append(cmd.Env, "CENTURION_DATABASE="+db)
	}
	var out, said strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &said
	// The exit status says only part of it: the answer is read.
	ran := cmd.Run()
	var a checkAnswer
	if json.Unmarshal([]byte(out.String()), &a) != nil || a.Format != checkFormat || a.Installed == nil {
		why := strings.TrimSpace(said.String())
		if why == "" && ran != nil {
			why = ran.Error()
		}
		if why == "" {
			why = "its answer is not one lgs reads"
		}
		return report{}, errors.New(why)
	}
	return in.reportOf(a, m.Release), nil
}

// ofTheSet says whether a workflow is one this install ships, which the update
// replaces: by its folder, and an installed one, which has none, by its name.
func (in *Installer) ofTheSet(w checkedWorkflow) bool {
	if w.Folder == "" {
		prefix, _, found := strings.Cut(w.Name, "/")
		return found && slices.Contains(folders.Tools, prefix)
	}
	at := resolved(w.Folder)
	own := []string{in.path("forma", "workflows")}
	for _, t := range folders.Tools {
		own = append(own, folders.Path(in.Home, t))
	}
	return slices.ContainsFunc(own, func(dir string) bool {
		rel, err := filepath.Rel(resolved(dir), at)
		return err == nil && filepath.IsLocal(rel)
	})
}

// reportOf words an answer.
func (in *Installer) reportOf(a checkAnswer, rel string) report {
	var stops, unsure, due, waits []string
	line := func(s string) string { return tool.Line(s, saidBytes) }
	runs := func(w checkedWorkflow) string {
		var out []string
		for _, r := range w.Waiting {
			out = append(out, r.Run+" ("+r.Status+")")
		}
		return strings.Join(out, ", ")
	}
	add := func(list *[]string, s string) {
		if s = line(s); !slices.Contains(*list, s) {
			*list = append(*list, s)
		}
	}
	one := func(w checkedWorkflow) {
		name := fmt.Sprintf("%s@%d", w.Name, w.Version)
		own := in.ofTheSet(w)
		if own {
			// The update replaces it; what waits goes on with its old form.
			if len(w.Waiting) > 0 {
				how := "waits on the old form of " + name
				if i := slices.IndexFunc(w.Findings, func(f finding) bool { return f.Stops }); i >= 0 {
					how += ", which would not go on as it is (" + w.Findings[i].What + ")"
				}
				add(&waits, runs(w)+": "+how)
			}
			return
		}
		where := " (installed)"
		if w.Folder != "" {
			where = " in " + w.Folder
		}
		if w.Verdict == "cannot_be_read" {
			add(&unsure, name+where+": "+w.Why)
		}
		for _, f := range w.Findings {
			switch {
			case f.Stops:
				s := name + where + ": " + f.What
				if len(w.Waiting) > 0 {
					s += "; runs that wait on it: " + runs(w)
				}
				add(&stops, s)
			case f.Finding == "cannot_tell":
				add(&unsure, name+where+": "+f.What)
			case f.Finding == "must_change":
				add(&due, fmt.Sprintf("%s%s: %s (before %s)", name, where, f.What, f.Before))
			}
		}
	}
	for _, w := range a.Workflows {
		one(w)
	}
	switch a.Installed.State {
	case "read", "no_database":
		for _, w := range a.Installed.Workflows {
			one(w)
		}
	default:
		add(&unsure, "the installed workflows: "+a.Installed.Why)
	}
	for _, u := range a.Unread {
		add(&unsure, u.Folder+": "+u.Why)
	}
	r := report{ask: len(stops)+len(unsure) > 0}
	part := func(head string, list []string) {
		if len(list) == 0 {
			return
		}
		r.lines = append(r.lines, head)
		for _, s := range list[:min(len(list), saidLines)] {
			r.lines = append(r.lines, "  "+s)
		}
		if n := len(list) - saidLines; n > 0 {
			r.lines = append(r.lines, fmt.Sprintf("  and %d more: 'centurion workflow check --installed --configured' of the new release lists them", n))
		}
	}
	part("these workflows of yours would stop working with release "+rel+":", stops)
	part("these could not be checked, so it is not known whether they would work:", unsure)
	part("these of yours work, and will have to change:", due)
	part("these runs wait on a workflow that this update replaces:", waits)
	return r
}
