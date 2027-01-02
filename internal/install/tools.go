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

// errNoCheck means a Centurion from before the check.
var errNoCheck = errors.New("this Centurion has no workflow check")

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
	Asks      *bool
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

// whole says whether every list is there, every item says both, and the top
// does not ask where no item does, which would be a reason lgs has not read.
func (a checkAnswer) whole() bool {
	if a.Asks == nil || a.Installed == nil || a.Workflows == nil || a.Unread == nil || a.Installed.Workflows == nil {
		return false
	}
	all := []answer{a.Installed.answer}
	for _, w := range append(slices.Clone(a.Workflows), a.Installed.Workflows...) {
		all = append(all, w.answer)
	}
	for _, u := range a.Unread {
		all = append(all, u.answer)
	}
	if slices.ContainsFunc(all, func(x answer) bool { return x.Asks == nil || x.Say == nil }) {
		return false
	}
	return !*a.Asks || slices.ContainsFunc(all, func(x answer) bool { return *x.Asks })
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

// halfway is a no to an update that an earlier one had partly made.
type halfway struct{ said string }

func (h halfway) Error() string   { return h.said }
func (halfway) Is(err error) bool { return err == ErrNotGoneOn }

// cutOff is the no to release rel as it stands: where an update to it was
// stopped after current was moved and before the manifest said so, its programs
// are in use, and the person is told both ways out.
func (in *Installer) cutOff(old manifest.Manifest, rel string, err error) error {
	at, linkErr := os.Readlink(in.path("current"))
	if linkErr != nil || old.Release == "" || old.Release == rel || at != filepath.Join("versions", rel) {
		return err
	}
	goOn := "with --go-on"
	if in.Restarted {
		goOn = "with " + GoOnEnv + "=1 before the command"
	}
	return halfway{fmt.Sprintf("an earlier update to release %s was stopped after its programs were put in place: the programs are already in place and in use, while the install is still recorded as %s. To finish it, run this again and answer yes, or %s. To go back, run: lgs update --release %s",
		rel, old.Release, goOn, old.Release)}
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
	switch {
	case errors.Is(err, errNoCheck):
		r = report{ask: true, lines: []string{fmt.Sprintf("the Centurion of release %s has no check of the installed workflows, so what would stop working is not known", m.Release)}}
	case err != nil:
		r = report{ask: true, lines: []string{fmt.Sprintf("could not check the installed workflows with the Centurion of release %s: %s. What would stop working is not known", m.Release, tool.Line(err.Error(), saidBytes))}}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, line := range r.lines {
		in.say("%s", line)
	}
	// What going on does to the database, for the question.
	does := ""
	d, err := in.databases()
	switch {
	case in.goingBack(old, m):
		if in.sayBack(ctx, m.Release, centurionOf(m, in.Platform)) {
			does = "Centurion's database is put back from the backup named above, and what stands now is set aside."
		}
	case err == nil && d.present():
		does = "Centurion's database is backed up before the new release changes it, and the runs that wait are kept."
	}
	switch {
	case !r.ask:
		return nil
	case in.GoOn:
		in.say("going on, as --go-on says")
		return nil
	case in.Ask != nil && in.Ask(ctx, does):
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
	// Said before the question: once the database is backed up with its store
	// elsewhere, there is no going back.
	if old.Release != "" && !in.goingBack(old, m) {
		if database, r, ok := in.checkJoin(ctx, filepath.Join(dir, "bin", "centurion")); ok && r.Refusal != nil {
			in.say("%s", noGoingBack(old, database, r))
			in.warnedBack = true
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
	// A usage error: it knows no such command or option.
	case errors.As(ran, &exit) && exit.ExitCode() == 2 && strings.Contains(said.String(), "unrecognized "):
		return report{}, errNoCheck
	case ran != nil && (!errors.As(ran, &exit) || exit.ExitCode() != 1):
		return report{}, fmt.Errorf("%w %s", ran, said.String())
	case err != nil || a.Format != checkFormat || !a.whole():
		if why := strings.TrimSpace(said.String()); why != "" {
			return report{}, errors.New(why)
		}
		return report{}, errors.New("its answer does not say of everything whether it has to be decided on")
	}
	return in.reportOf(a, m.Release, in.setOf(ctx)), nil
}

// theSet is what lgs knows of the workflows it and the tools installed: the
// digests it recorded or can ask for, their names with their versions, and the
// names of Forma's in its folder.
type theSet struct{ digests, names, forma map[string]bool }

// setOf reads it from the grants lgs wrote, which hold digests, from the
// shipped workflows of the releases unpacked here, and from Forma's folder as it
// stands: it runs no forma, which would write the folder again.
func (in *Installer) setOf(ctx context.Context) theSet {
	forma := in.path("forma", "workflows")
	set := theSet{map[string]bool{}, map[string]bool{}, formasByName(forma)}
	if config, err := os.ReadFile(in.path("centurion", "config.toml")); err == nil {
		for _, g := range folders.Grants(string(config)) {
			set.digests[g.Digest] = true
		}
	}
	// only, when it is not nil, are the workflows of the folder that count.
	add := func(folder string, only map[string]bool) {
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
			if data, err := os.ReadFile(b); err == nil && json.Unmarshal(data, &w) == nil && (only == nil || only[of.Prefix+"/"+w.Name]) {
				set.names[fmt.Sprintf("%s/%s@%d", of.Prefix, w.Name, w.Version)] = true
			}
		}
		// Best effort: the installed Centurion says it of its own forms.
		if found, err := in.digests(ctx, folder); err == nil {
			for _, d := range found {
				if only == nil || only[d.Name] {
					set.digests[d.Digest] = true
				}
			}
		}
	}
	releases, _ := os.ReadDir(in.path("versions"))
	for _, r := range releases {
		add(in.shipped(r.Name()), nil)
	}
	add(forma, set.forma)
	delete(set.digests, "")
	return set
}

// formasByName are the workflows in Forma's folder that are Forma's by name:
// those lgs knows Forma to start and the children they list. A folder that
// cannot be read has none, so that everything in it is asked about.
func formasByName(folder string) map[string]bool {
	names := map[string]bool{}
	if _, err := os.ReadFile(filepath.Join(folder, folders.File)); err != nil {
		return names
	}
	for _, own := range formaOwn {
		names["forma/"+own] = true
		var w struct{ Children []string }
		data, err := os.ReadFile(filepath.Join(folder, own, "bundle.json"))
		if err != nil || json.Unmarshal(data, &w) != nil {
			continue
		}
		for _, child := range w.Children {
			name, _, _ := strings.Cut(child, "@")
			names[name] = true
		}
	}
	return names
}

// of says whether a workflow is one the update replaces: by its folder; an
// installed one, which has none, by its digest. A Centurion before 0.5.0 stored
// no digest, and then only its name and version tell, which byName says.
func (in *Installer) of(set theSet, w checkedWorkflow) (own, byName bool) {
	if w.Folder != "" {
		at := resolved(w.Folder)
		within := func(dir string) bool {
			rel, err := filepath.Rel(resolved(dir), at)
			return err == nil && filepath.IsLocal(rel)
		}
		// A person may have added one to Forma's folder.
		if within(in.path("forma", "workflows")) {
			return set.forma[w.Name], false
		}
		return slices.ContainsFunc(folders.Tools, func(t string) bool { return within(folders.Path(in.Home, t)) }), false
	}
	if w.Digest != "" {
		return set.digests[w.Digest], false
	}
	own = set.names[fmt.Sprintf("%s@%d", w.Name, w.Version)]
	return own, own
}

// reportOf is what is said of a whole answer: first Centurion's lines about
// what is to be decided, then its other lines, and of the workflows the update
// replaces only the runs that wait on them.
func (in *Installer) reportOf(a checkAnswer, rel string, set theSet) report {
	var decide, know, waiting, taken []string
	runs := map[string][]string{} // by the workflow they wait on
	ask := false
	add := func(list *[]string, l string) {
		if l = tool.Line(l, lineBytes); !slices.Contains(*list, l) {
			*list = append(*list, l)
		}
	}
	said := func(x answer, what string) {
		list, lines := &know, slices.DeleteFunc(slices.Clone(x.Say), func(l string) bool { return strings.TrimSpace(l) == "" })
		if *x.Asks {
			list, ask = &decide, true
			if len(lines) == 0 {
				lines = []string{what + ": Centurion gave no reason"}
			}
		}
		for _, l := range lines {
			add(list, l)
		}
	}
	for _, w := range append(slices.Clone(a.Workflows), a.Installed.Workflows...) {
		name := fmt.Sprintf("%s@%d", w.Name, w.Version)
		own, byName := in.of(set, w)
		if !own {
			said(w.answer, name)
			continue
		}
		// The update replaces it; what waits goes on with its old form.
		if byName && *w.Asks {
			add(&taken, name)
		}
		on := tool.Line(name, saidBytes)
		if *w.Asks {
			on += ", which Centurion's check flags without saying whether these runs go on"
		}
		for _, r := range w.Waiting {
			if runs[on] == nil {
				waiting = append(waiting, on)
			}
			run := tool.Line(r.Run+" ("+r.Status+")", saidBytes)
			if !slices.Contains(runs[on], run) {
				runs[on] = append(runs[on], run)
			}
		}
	}
	said(a.Installed.answer, "the installed workflows")
	for _, u := range a.Unread {
		said(u.answer, u.Folder)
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
	for i, on := range waiting {
		waiting[i] = on + ": " + strings.Join(runs[on], ", ")
	}
	part("kept, and waiting on a workflow that this update replaces:", waiting)
	if len(taken) > 0 {
		taken = []string{strings.Join(taken, ", ")}
	}
	part("taken for lgs's own by name, as an earlier Centurion kept no digest (one you made under such a name would stop):", taken)
	return r
}
