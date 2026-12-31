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
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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

// GoOnEnv, set to 1, says what --go-on says. An lgs passes it on to the one it
// replaces itself with.
const GoOnEnv = "LGS_GO_ON"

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
	Digest   string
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
	// ownStops says that a workflow the update replaces would stop.
	ownStops bool
}

// toolsChange says whether what is installed has to be checked before release m
// is: it brings another Centurion than the installed one, or it is installed
// over a database that an uninstall kept.
func (in *Installer) toolsChange(old manifest.Manifest, m release.Manifest) bool {
	now := installedCenturionOf(old)
	if now == "" {
		d, err := in.databases()
		return err == nil && d.present()
	}
	return old.Release != m.Release && now != centurionOf(m, in.Platform)
}

// askUnlessStopped is askTools, which a signal ends as a no does: what an lgs
// before this one changed is then put back, and nothing is left behind.
func (in *Installer) askUnlessStopped(ctx context.Context, old manifest.Manifest, m release.Manifest, tmp string) error {
	var stopping []os.Signal
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGHUP, syscall.SIGTERM} {
		if !signal.Ignored(s) {
			stopping = append(stopping, s)
		}
	}
	asking, stop := signal.NotifyContext(ctx, stopping...)
	defer stop()
	err := in.askTools(asking, old, m, tmp)
	if asking.Err() != nil {
		return fmt.Errorf("stopped before release %s was installed: %w", m.Release, ErrNotGoneOn)
	}
	return err
}

// askTools fetches the Centurion of release m, has it check what is installed,
// says what it found, and returns nil when the install may go on.
func (in *Installer) askTools(ctx context.Context, old manifest.Manifest, m release.Manifest, tmp string) error {
	r, err := in.checkTools(ctx, old, m, tmp)
	if err != nil {
		r = report{ask: true, lines: []string{fmt.Sprintf("could not check the installed workflows with the Centurion of release %s: %s. What would stop working is not known", m.Release, tool.Line(err.Error(), saidBytes))}}
	}
	if ctx.Err() != nil {
		return ctx.Err()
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
	case in.Ask != nil && in.Ask(ctx):
		return nil
	case in.Ask != nil:
		return fmt.Errorf("release %s was not installed: %w", m.Release, ErrNotGoneOn)
	}
	again := "run this again with --go-on"
	if in.Restarted {
		// An lgs from before this check, which knows no flag for it, is back in
		// place: it passes its environment on.
		again = "run the same command with " + GoOnEnv + "=1 before it"
	}
	return fmt.Errorf("release %s was not installed: %w. To install it all the same, %s", m.Release, ErrNotGoneOn, again)
}

// checkTools runs `workflow check --installed --configured` of the Centurion of
// release m over this home.
func (in *Installer) checkTools(ctx context.Context, old manifest.Manifest, m release.Manifest, tmp string) (report, error) {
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
	// The exit status says only part of it: the answer is read, and a status
	// that nothing in it explains is no answer.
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
	missing := a.Workflows == nil || a.Unread == nil ||
		(a.Installed.State == "read" && a.Installed.Workflows == nil)
	if missing {
		return report{}, errors.New("its answer lacks a list of what was checked")
	}
	r := in.reportOf(a, m.Release, in.setOf(ctx, old, tmp))
	var exit *exec.ExitError
	switch {
	case ran == nil:
	case errors.As(ran, &exit) && exit.ExitCode() == 1 && r.ask:
	case errors.As(ran, &exit) && exit.ExitCode() == 1 && r.ownStops:
	default:
		return report{}, fmt.Errorf("it ended with %w, which nothing in its answer explains", ran)
	}
	return r, nil
}

// theSet is what lgs knows of the workflows it and the tools installed: the
// digests it recorded or can ask for, and their names with their versions.
type theSet struct{ digests, names map[string]bool }

// setOf reads it from the grants lgs wrote, which hold digests, and from the
// shipped workflows of the releases unpacked here and of the installed Forma.
func (in *Installer) setOf(ctx context.Context, old manifest.Manifest, tmp string) theSet {
	set := theSet{map[string]bool{}, map[string]bool{}}
	if config, err := os.ReadFile(in.path("centurion", "config.toml")); err == nil {
		for _, g := range folders.Grants(string(config)) {
			set.digests[g.Digest] = true
		}
	}
	add := func(folder string) {
		data, err := os.ReadFile(filepath.Join(folder, folders.File))
		var of struct{ Prefix string }
		if err != nil || json.Unmarshal(data, &of) != nil {
			return
		}
		bundles, _ := filepath.Glob(filepath.Join(folder, "*", "bundle.json"))
		for _, b := range bundles {
			var w struct {
				Name    string
				Version int
			}
			if data, err := os.ReadFile(b); err == nil && json.Unmarshal(data, &w) == nil {
				set.names[fmt.Sprintf("%s/%s@%d", of.Prefix, w.Name, w.Version)] = true
			}
		}
		// Best effort: the installed Centurion says it of its own forms.
		if found, err := in.digests(ctx, folder); err == nil {
			for _, d := range found {
				set.digests[d.Digest] = true
			}
		}
	}
	releases, _ := os.ReadDir(in.path("versions"))
	for _, r := range releases {
		add(in.shipped(r.Name()))
	}
	if old.Release != "" {
		dir := filepath.Join(tmp, "forma-installed")
		if _, _, err := in.formaCopy(ctx, dir); err == nil {
			add(dir)
		}
	}
	delete(set.digests, "")
	return set
}

// of says whether a workflow is one the update replaces: by its folder; an
// installed one, which has none, by its digest. A Centurion before 0.5.0 stored
// no digest, and then only its name and version tell, which byName says.
func (in *Installer) of(set theSet, w checkedWorkflow) (own, byName bool) {
	if w.Folder != "" {
		at := resolved(w.Folder)
		dirs := []string{in.path("forma", "workflows")}
		for _, t := range folders.Tools {
			dirs = append(dirs, folders.Path(in.Home, t))
		}
		return slices.ContainsFunc(dirs, func(dir string) bool {
			rel, err := filepath.Rel(resolved(dir), at)
			return err == nil && filepath.IsLocal(rel)
		}), false
	}
	if w.Digest != "" {
		return set.digests[w.Digest], false
	}
	own = set.names[fmt.Sprintf("%s@%d", w.Name, w.Version)]
	return own, own
}

// reportOf words an answer.
func (in *Installer) reportOf(a checkAnswer, rel string, set theSet) report {
	var stops, unsure, due, waits, taken []string
	ownStops := false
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
		own, byName := in.of(set, w)
		if own {
			// The update replaces it; what waits goes on with its old form.
			i := slices.IndexFunc(w.Findings, func(f finding) bool { return f.Stops })
			if i >= 0 {
				ownStops = true
				if byName {
					add(&taken, name)
				}
			}
			if len(w.Waiting) > 0 {
				how := "waits on the old form of " + name
				if i >= 0 {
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
		unknown := func(what string) {
			add(&unsure, name+where+": "+what)
		}
		var must, untold bool
		for _, f := range w.Findings {
			switch {
			case f.Finding == "must_change" && f.Stops:
				must = true
				s := name + where + ": " + f.What
				if len(w.Waiting) > 0 {
					s += "; runs that wait on it: " + runs(w)
				}
				add(&stops, s)
			case f.Finding == "must_change" && f.Before != "":
				must = true
				add(&due, fmt.Sprintf("%s%s: %s (before %s)", name, where, f.What, f.Before))
			case f.Finding == "cannot_tell":
				untold = true
				unknown(f.What)
			case f.Finding == "could_use":
			default:
				unknown("a finding lgs does not know: " + f.Finding + " " + f.What)
			}
		}
		switch w.Verdict {
		case "fine", "could_use":
		case "must_change":
			if !must {
				unknown("it must change, and nothing says how")
			}
		case "cannot_tell":
			if !untold {
				unknown("Centurion cannot tell")
			}
		case "cannot_be_read":
			unknown(w.Why)
		default:
			unknown("a verdict lgs does not know: " + w.Verdict)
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
	r := report{ask: len(stops)+len(unsure) > 0, ownStops: ownStops}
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
	part("these are taken for lgs's own by name, since an earlier Centurion kept no digest of them; one you made yourself under such a name would stop:", taken)
	return r
}
