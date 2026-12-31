package install

// Before an update or a going back changes anything, the Centurion it brings
// checks the installed workflows: it reads them and changes nothing. It says of
// each whether a person has to decide on it, and in which words. A check that
// could not be made is for the person to decide on too. Nothing holds an update
// up for good: the person can always go on.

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

// The most of one text of another program that is said. A line of the check is
// Centurion's own wording and is given more room.
const (
	saidBytes = 400
	lineBytes = 4000
)

// GoOnEnv, set to 1, says what --go-on says. An lgs passes it on to the one it
// replaces itself with.
const GoOnEnv = "LGS_GO_ON"

// ErrNotGoneOn means an update was not made because of what it would stop.
var ErrNotGoneOn = errors.New("nothing was changed")

// An answer is what the check says of one thing: whether a person has to decide
// on it, and the lines to print.
type answer struct {
	Asks *bool
	Say  []string
}

type checkedWorkflow struct {
	answer
	Name    string
	Version int
	Folder  string
	Digest  string
	Waiting []struct{ Run, Status string } `json:"waiting_runs"`
}

type checkAnswer struct {
	Format    string
	Workflows []checkedWorkflow
	Unread    []struct {
		answer
		Folder string
	}
	Installed *struct {
		answer
		Workflows []checkedWorkflow
	}
}

// whole says whether every list is there, and every item says both.
func (a checkAnswer) whole() bool {
	if a.Installed == nil || a.Workflows == nil || a.Unread == nil || a.Installed.Workflows == nil {
		return false
	}
	all := []answer{a.Installed.answer}
	for _, w := range append(slices.Clone(a.Workflows), a.Installed.Workflows...) {
		all = append(all, w.answer)
	}
	for _, u := range a.Unread {
		all = append(all, u.answer)
	}
	return !slices.ContainsFunc(all, func(x answer) bool { return x.Asks == nil || x.Say == nil })
}

// A report is what is said of a check. ask is true when a person has to decide.
type report struct {
	lines []string
	ask   bool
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
	// It exits 1 when something stops or could not be checked; the answer says
	// what that means here.
	ran := cmd.Run()
	var a checkAnswer
	var exit *exec.ExitError
	switch err := json.Unmarshal([]byte(out.String()), &a); {
	case ran != nil && (!errors.As(ran, &exit) || exit.ExitCode() != 1):
		return report{}, fmt.Errorf("%w %s", ran, said.String())
	case err != nil || a.Format != checkFormat || !a.whole():
		if why := strings.TrimSpace(said.String()); why != "" {
			return report{}, errors.New(why)
		}
		return report{}, errors.New("its answer does not say of everything whether it has to be decided on")
	}
	return in.reportOf(a, m.Release, in.setOf(ctx, old, tmp)), nil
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

// reportOf is what is said of a whole answer: Centurion's lines, and of the
// workflows the update replaces only the runs that wait on them.
func (in *Installer) reportOf(a checkAnswer, rel string, set theSet) report {
	var decide, know, waits, taken []string
	ask := false
	add := func(list *[]string, lines ...string) {
		for _, l := range lines {
			if l = tool.Line(l, lineBytes); !slices.Contains(*list, l) {
				*list = append(*list, l)
			}
		}
	}
	said := func(x answer) {
		list := &know
		if *x.Asks {
			list, ask = &decide, true
		}
		add(list, x.Say...)
	}
	for _, w := range append(slices.Clone(a.Workflows), a.Installed.Workflows...) {
		own, byName := in.of(set, w)
		if !own {
			said(w.answer)
			continue
		}
		// The update replaces it; what waits goes on with its old form.
		name := fmt.Sprintf("%s@%d", w.Name, w.Version)
		if byName && *w.Asks {
			add(&taken, name)
		}
		for _, r := range w.Waiting {
			how := r.Run + " (" + r.Status + "): waits on the old form of " + name
			if *w.Asks {
				how += ", which may not go on as it is"
			}
			add(&waits, how)
		}
	}
	said(a.Installed.answer)
	for _, u := range a.Unread {
		said(u.answer)
	}
	r := report{ask: ask}
	part := func(head string, list []string) {
		if len(list) == 0 {
			return
		}
		r.lines = append(r.lines, head)
		for _, l := range list {
			r.lines = append(r.lines, "  "+l)
		}
	}
	part("with release "+rel+", these are for you to decide:", decide)
	part("with release "+rel+", to know:", know)
	part("these runs wait on a workflow that this update replaces:", waits)
	part("these are taken for lgs's own by name, since an earlier Centurion kept no digest of them; one you made yourself under such a name would stop:", taken)
	return r
}
