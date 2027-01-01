package install

// An older Centurion refuses a database that a newer one has opened, and a newer
// one may change what is stored without changing its schema. So before an
// update to another Centurion than the one that last used the database, lgs has
// the newer one back it up, and going back to an older release has the newer
// one put the backup of that version back.
//
// Centurion does the copying, the checking and the restoring, and says which
// version last used the files; lgs writes no database and keeps no note of its
// own. It chooses which of the two is needed, keeps the databases quiet across
// the switch, and says what was done.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/textual"
	"github.com/locusipse/legatus/internal/tool"
)

// What `db restore --check` says of what stands.
const (
	standingNone    = "none"
	standingDamaged = "damaged"
	versionUnknown  = "unknown"
)

// takingUp is where the steps are that take up what was set aside.
const takingUp = "https://github.com/locusipse/legatus/blob/main/docs/install.md#taking-up-what-was-set-aside"

// databases are the engine's database, by the name a daemon's locks go by, and
// Centurion's store when the environment names it. Centurion follows their
// links.
type databases struct{ Name, Store string }

// databases are those of this install, or those the environment names, as
// Centurion reads it.
func (in *Installer) databases() (databases, error) {
	engine, err := service.Database(in.path("centurion"))
	if env := os.Getenv("CENTURION_DATABASE"); env != "" && err == nil {
		engine = env
		if env != ":memory:" {
			engine, err = filepath.Abs(env)
		}
	}
	if err != nil {
		return databases{}, err
	}
	d := databases{Name: engine, Store: os.Getenv("CENTURION_STORE")}
	if d.Store != "" {
		d.Store, err = filepath.Abs(d.Store)
	}
	return d, err
}

// files are the names of the two databases.
func (d databases) files() [2]string {
	store := d.Store
	if store == "" {
		store = strings.TrimSuffix(d.Name, filepath.Ext(d.Name)) + "-store.db"
	}
	return [2]string{d.Name, store}
}

// present says whether either is there, also as a link that leads nowhere:
// Centurion refuses such a one, and no update may go on as if it held nothing.
func (d databases) present() bool {
	for _, f := range d.files() {
		if _, err := os.Lstat(f); err == nil {
			return true
		}
	}
	return false
}

// quiet stops this install's daemon when it is not at work and keeps the
// database unwritten until release is called.
func (in *Installer) quiet(ctx context.Context, d databases) (locks []*os.File, release func(), err error) {
	served, _ := service.Locked(d.Name + ".serve.lock")
	locks, release, err = in.daemons().Quiet(ctx, d.Name)
	if err == nil && served {
		in.stopped = true
		in.say("stopped Centurion's daemon, which was running")
	}
	return locks, release, err
}

// daemons is how this install's daemon is asked and stopped.
func (in *Installer) daemons() service.Set {
	return service.Set{Centurion: in.path("centurion"), CLI: in.path("current", "centurion", "bin", "centurion"),
		Holders: ", such as an 'lgs repair', an 'lgs catch-up' or the screen of lgs that waits at a question (Ctrl-C there keeps the run)"}
}

// atWork is why the database of release old cannot be had just now, or nil. An
// update asks before it downloads; an idle daemon is stopped only for the
// backup.
func (in *Installer) atWork(ctx context.Context, old manifest.Manifest) error {
	// An update cut off in the switch is finished or undone first.
	if old.Release == "" || !in.isCurrent(old.Release) {
		return nil
	}
	d, err := in.databases()
	if err != nil || !d.present() {
		return nil
	}
	return in.daemons().AtWork(ctx, d.Name)
}

// isCurrent says whether current points at release rel.
func (in *Installer) isCurrent(rel string) bool {
	at, err := os.Readlink(in.path("current"))
	return err == nil && at == filepath.Join("versions", rel)
}

// older says whether release a comes before b: their names are numbers with
// dots between them.
func older(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		n, errn := strconv.Atoi(x[i])
		m, errm := strconv.Atoi(y[i])
		switch {
		case errn != nil || errm != nil:
			if x[i] != y[i] {
				return x[i] < y[i]
			}
		case n != m:
			return n < m
		}
	}
	return len(x) < len(y)
}

// centurionOf is the version of Centurion in release m.
func centurionOf(m release.Manifest, platform string) string {
	assets, err := m.For(platform)
	if err != nil {
		return ""
	}
	for _, a := range assets {
		if a.Component == "centurion" {
			return a.Version
		}
	}
	return ""
}

// installedCenturionOf is the version of Centurion in the install old, or "".
func installedCenturionOf(old manifest.Manifest) string {
	for _, c := range old.Components {
		if c.Name == "centurion" {
			return c.Version
		}
	}
	return ""
}

// databaseEnv is this process's environment for a command of this install's
// Centurion, with the databases d.
func (in *Installer) databaseEnv(d databases) []string {
	env := append(in.centurionEnv(), "CENTURION_DATABASE="+d.Name)
	if d.Store != "" {
		env = append(env, "CENTURION_STORE="+d.Store)
	}
	return env
}

// tool is a program that has the db commands, and what it says of the database:
// of the releases unpacked here, and rel in root when that is given, the newest
// first. A newer program reads what an older one cannot.
func (in *Installer) tool(ctx context.Context, d databases, rel, root string) (dbTool, checked, *unfinished, error) {
	entries, err := os.ReadDir(in.path("versions"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return dbTool{}, checked{}, nil, err
	}
	at := map[string]string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			at[e.Name()] = in.path("versions", e.Name())
		}
	}
	if root != "" {
		at[rel] = root
	}
	newest := slices.SortedFunc(maps.Keys(at), func(a, b string) int {
		if older(a, b) {
			return 1
		}
		return -1
	})
	why := errors.New("no release at hand has Centurion's db commands")
	for _, r := range newest {
		t := dbTool{program: filepath.Join(at[r], "centurion", "bin", "centurion"), env: in.databaseEnv(d), d: d}
		if !isExecutable(t.program) {
			continue
		}
		u, err := t.status(ctx)
		if err == nil && u != nil {
			return t, checked{}, u, nil
		}
		var c checked
		if err == nil {
			c, err = t.check(ctx)
		}
		if err == nil {
			return t, c, nil, nil
		}
		why = err
	}
	return dbTool{}, checked{}, nil, why
}

// back says whether release target's Centurion, going back from what is
// installed, cannot use what stands as it is.
func back(c checked, target string, goingBack bool) bool {
	switch {
	case c.Standing == standingNone:
		return false
	case c.Version == versionUnknown || c.Version == "":
		return goingBack
	}
	return older(target, c.Version)
}

// What the database needs before and after release m is installed: backup is to
// back it up first, from to put that backup back once it is
// installed, and unopened that a backup is there and the database is still to
// be brought up to date.
type need struct {
	databases databases
	tool      dbTool
	backup    bool
	from      string
	unopened  string
}

// needs looks at what stands, and ends what an earlier restore left unfinished.
// Release rel, with Centurion target, is to be installed over now, the
// installed Centurion; root is where rel is, or "" before it is unpacked.
func (in *Installer) needs(ctx context.Context, rel, target, now string, goingBack bool, root string) (need, error) {
	var n need
	d, err := in.databases()
	if err != nil {
		return n, err
	}
	n.databases = d
	if !d.present() {
		return n, nil
	}
	if home, err := service.Database(in.path("centurion")); err == nil && home != d.Name {
		in.say("CENTURION_DATABASE names %s, not the database of this install, %s: what is backed up or put back is the named one", d.Name, home)
	}
	t, c, u, toolErr := in.tool(ctx, d, rel, root)
	if toolErr == nil && u != nil {
		if err := in.endRestore(ctx, t, u, target); err != nil {
			return n, err
		}
		c, toolErr = t.check(ctx)
	}
	if toolErr != nil {
		// Nothing here can say what stands, or back it up.
		switch {
		case target == now:
			return n, nil
		case now == "" && !goingBack:
			in.say("Centurion's database in %s cannot be looked at with what is here (%v); it is left as it is", d.Name, toolErr)
			return n, nil
		}
		// The steps end the message, as below.
		return n, fmt.Errorf("release %s has another Centurion than the one that last used Centurion's database, and its database cannot be backed up (%v); %s. Backups made before, if any, are in %s.\n%s",
			rel, toolErr, in.untouched(), filepath.Join(filepath.Dir(d.Name), "backups", filepath.Base(d.Name)), in.byHand(d))
	}
	n.tool = t
	switch {
	case c.Standing == standingDamaged && c.Version != target:
		// The steps end the message, so that they can be pasted as they are.
		return n, fmt.Errorf("the database %s of Centurion is damaged, so it can be neither backed up nor set aside; %s.\n%s",
			d.Name, in.untouched(), in.byHand(d))
	case c.Standing == standingNone:
		return n, nil
	case c.Version == target:
		// Cut off while it was brought up to date, it says its new version.
		status := t.migrations
		if now == target {
			status = func(ctx context.Context) ([]byte, error) {
				return in.installedCenturion(ctx, d, "--json", "db", "status")
			}
		}
		if !unapplied(status(ctx)) {
			return n, nil
		}
		for _, b := range c.Backups {
			if b.Sound && older(b.Version, target) {
				n.unopened = b.Folder
				return n, nil
			}
		}
		n.backup = true
		return n, nil
	case !back(c, target, goingBack):
		n.backup = true
		return n, nil
	}
	var why string
	if n.from, _, why = fitting(c, target); n.from == "" {
		return n, fmt.Errorf("release %s has another Centurion than the one that last used Centurion's database, and there is no backup that it can use%s; %s.\n%s",
			rel, why, in.untouched(), in.byHand(d))
	}
	return n, nil
}

// fitting is the newest backup of version that can be put back and when it was
// made, or why there is none.
func fitting(c checked, version string) (folder, made, why string) {
	for _, b := range c.Backups {
		switch {
		case b.Version != version:
		case !b.Sound:
			why = fmt.Sprintf(" (%s: %s)", b.Folder, b.Problem)
		case !b.Room:
			why = fmt.Sprintf(" (there is no room to put back %s)", b.Folder)
		default:
			return b.Folder, b.Made, ""
		}
	}
	return "", "", why
}

// sayBack says what going back to release rel, with Centurion target, means,
// when there is a backup to put back. It only reads, so that it can be said
// before anything is asked, and reports whether there is one.
func (in *Installer) sayBack(ctx context.Context, rel, target string) bool {
	d, err := in.databases()
	if err != nil || !d.present() {
		return false
	}
	_, c, u, err := in.tool(ctx, d, "", "")
	if err != nil || u != nil || c.Version == target || !back(c, target, true) {
		return false
	}
	from, made, _ := fitting(c, target)
	if from != "" {
		in.say("going back to release %s puts Centurion's database back as backed up on %s, in %s. Runs since then are not shown (%s says how to get at them), and a run that was open then is open again, also one that has ended since: look at what it did before you answer it", rel, made, from, takingUp)
	}
	return from != ""
}

// endRestore finishes a restore that was begun for the Centurion that is to use
// the database, and else undoes it where something stood before it.
func (in *Installer) endRestore(ctx context.Context, t dbTool, u *unfinished, target string) error {
	from := ""
	if u.For != target && u.SetAside != "" {
		from = u.SetAside
	}
	locks, unlock, err := in.quiet(ctx, t.d)
	if err != nil {
		return err
	}
	defer unlock()
	t.locks = locks
	if from == "" {
		in.say("an earlier restore of Centurion's database did not end; finishing it")
	} else {
		in.say("an earlier restore of Centurion's database did not end; putting back what stood before it, from %s", from)
	}
	aside, err := t.restore(ctx, from)
	if err == nil {
		in.ended = "an earlier restore of Centurion's database that had not ended was finished first"
		if from != "" {
			in.ended = "an earlier restore of Centurion's database that had not ended was undone first: what stood before it, from " + from + ", stands again"
		}
	}
	in.sayAside(t.d, aside)
	return err
}

// backUp has the database backed up, with the daemon stopped and kept off until
// release is called.
func (in *Installer) backUp(ctx context.Context, n need) (backup string, release func(), err error) {
	refused := func(err error) error {
		return fmt.Errorf("back up Centurion's database before the update: %w; %s", err, in.untouched())
	}
	locks, release, err := in.quiet(ctx, n.databases)
	if err != nil {
		return "", nil, refused(err)
	}
	n.tool.locks = locks
	b, said, err := n.tool.backup(ctx)
	if err != nil {
		release()
		return "", nil, refused(err)
	}
	in.sayBackedUp(b, said)
	return b.Folder, release, nil
}

// backUpMoved backs up what an import has put into this install's home, so that
// it can be brought up to date. A database elsewhere is left as it is: the old
// install may go on using it.
func (in *Installer) backUpMoved(ctx context.Context, m release.Manifest) (backup string, d databases, err error) {
	d, err = in.databases()
	if err != nil || d.Store != "" || !strings.HasPrefix(d.Name, in.path("centurion")+string(filepath.Separator)) {
		return "", d, err
	}
	n, err := in.needs(ctx, m.Release, centurionOf(m, in.Platform), "", false, "")
	if err != nil || !n.backup {
		return n.unopened, d, err
	}
	locks, release, err := in.quiet(ctx, d)
	if err != nil {
		return "", d, err
	}
	defer release()
	n.tool.locks = locks
	b, said, err := n.tool.backup(ctx)
	if err != nil {
		return "", d, err
	}
	in.sayBackedUp(b, said)
	return b.Folder, d, nil
}

func (in *Installer) sayBackedUp(b backedUp, said string) {
	by := ""
	if b.Version != versionUnknown {
		by = ", as Centurion " + b.Version + " used it,"
	}
	in.say("backed up Centurion's database%s in %s", by, b.Folder)
	for _, l := range strings.Split(strings.TrimSpace(said), "\n") {
		if l != "" {
			in.say("%s", tool.Line(l, saidBytes))
		}
	}
}

// restoreDatabase restores the backup the need names, under the locks the caller holds.
func (in *Installer) restoreDatabase(ctx context.Context, n need) error {
	if err := reached("restoring"); err != nil {
		return err
	}
	aside, err := n.tool.restore(ctx, n.from)
	if err != nil {
		return err
	}
	in.say("Centurion's database is now as it was backed up in %s", n.from)
	in.sayAside(n.databases, aside)
	return nil
}

func (in *Installer) sayAside(d databases, aside string) {
	if aside != "" {
		in.say("what stood in %s is kept in %s, which lgs does not remove", d.Name, aside)
	}
}

// byHand is what a person runs to go back with an empty database. lgs moves
// nothing itself.
func (in *Installer) byHand(d databases) string {
	aside, steps := in.setAside(d)
	return "To go on with an empty database, paste this, then run the same lgs command again. The first line stops the daemon, also one at work: a model turn under way is lost and still paid, so waiting for the run to end is the safe way. Your runs stay in " + aside +
		" (to have them again: update, stop the daemon, and move the files back):\n\n    " + strings.Join(steps, " && \\\n    ") + "\n"
}

// setAside are the commands that stop the daemon and move the database and the
// store into aside.
func (in *Installer) setAside(d databases) (aside string, steps []string) {
	at := time.Now
	if in.Now != nil {
		at = in.Now
	}
	aside = filepath.Join(filepath.Dir(d.Name), "set-aside-by-hand-"+at().UTC().Format("2006-01-02T150405"))
	move := func(into string, files ...string) string {
		var names []string
		for _, f := range files {
			for _, end := range []string{"", "-wal", "-shm", "-journal"} {
				names = append(names, quoted(f+end))
			}
		}
		return "for f in " + strings.Join(names, " ") + "; do if [ -e \"$f\" ] || [ -L \"$f\" ]; then mv \"$f\" " + quoted(into) + "/ || exit 1; fi; done"
	}
	files := d.files()
	// Two folders: the two files may have one name in different places.
	steps = []string{
		quoted(in.path("bin", "centurion")) + " --daemon join serve stop",
		"mkdir " + quoted(aside) + " " + quoted(filepath.Join(aside, "store")),
		"(" + move(aside, files[0]) + ")",
		"(" + move(filepath.Join(aside, "store"), files[1]) + ")",
		"(" + move(aside, d.Name+".restore.json") + ")",
	}
	return aside, steps
}

// backByHand is how a person goes back to release old after an update to rel
// whose backup lgs cannot use, as the store was not joined when it was made.
// The older Centurion may have no restore, so that of rel puts it back.
func (in *Installer) backByHand(d databases, old, rel, backup string) string {
	aside, steps := in.setAside(d)
	steps = append(steps,
		quoted(in.path("bin", "lgs"))+" update --release "+textual.ShellWord(old),
		quoted(in.path("versions", rel, "centurion", "bin", "centurion"))+" --database "+quoted(d.Name)+
			" --daemon never db restore --from "+quoted(backup)+" --yes")
	return "To go back to release " + old + " all the same, by hand, paste this. It puts back what was backed up before this update: " +
		"the runs are listed again, and Centurion's daemon cannot start there, as it could not before. What stands now, with what " +
		"was done since, stays in " + aside + ". The first line stops the daemon, also one at work:\n\n    " +
		strings.Join(steps, " && \\\n    ") + "\n"
}

// quoted is p as a shell reads it, always in quotes.
func quoted(p string) string { return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'" }

// untouched says of a refusal what did change before it.
func (in *Installer) untouched() string {
	var did []string
	if in.ended != "" {
		did = append(did, in.ended)
	}
	if in.joinedStore != "" {
		did = append(did, "Centurion's store was joined to "+in.joinedStore+", which does no harm and is not undone")
	}
	if did != nil {
		return strings.Join(did, "; ") + "; nothing else was changed" + in.butItself()
	}
	return "nothing was changed" + in.butItself()
}

// butItself says what did change although an update is refused.
func (in *Installer) butItself() string {
	if in.Restarted {
		return " but lgs itself, which is already the new one"
	}
	return ""
}

// Settle ends what going back owes once an older lgs has installed, or failed
// to: with its release installed the backup is put back; else nothing is.
func (in *Installer) Settle(ctx context.Context) error {
	unlock, err := in.lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := manifest.Read(in.Home)
	if err != nil {
		return err
	}
	// The older release stayed out: nothing is owed.
	if old.Release == in.owedFrom {
		return nil
	}
	in.unlistFormaHome(old.Release)
	failed := func(err error) error {
		// bin/lgs may be an older one that knows nothing of this.
		return fmt.Errorf("release %s is installed, but Centurion's database was not put back; run 'lgs update', then go back again. What stands in the way: %w", old.Release, err)
	}
	target := installedCenturionOf(old)
	n, err := in.needs(ctx, old.Release, target, "", true, "")
	if err != nil {
		return failed(err)
	}
	if n.from == "" {
		return nil
	}
	locks, release, err := in.quiet(ctx, n.databases)
	if err != nil {
		return failed(err)
	}
	defer release()
	n.tool.locks = locks
	if err := in.restoreDatabase(ctx, n); err != nil {
		return failed(err)
	}
	return nil
}
