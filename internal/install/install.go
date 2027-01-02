// Package install installs, updates, checks and uninstalls one Legatus home.
//
// An install is a transaction. It holds a lock on the home, removes what an
// interrupted run left, and downloads and verifies every file and checks
// every bin/ and share/ name before it changes anything installed. If a
// later step fails it puts current, bin/, share/ and manifest.json back, so
// a failed install leaves the previous one working.
//
//	bin/               lgs and one launcher per program
//	share/<name>/      copies of the components' share/ entries
//	current            link to versions/<release>
//	versions/          the current release and the one before it
//	manifest.json      what is installed
//	run/               the control sockets of running viewers
//	forma/ planar/ centurion/   each tool's home
package install

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/archive"
	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
)

// Program is this program's name in bin/ and in a release.
const Program = "lgs"

// Files an unpacked release keeps beside its components.
const (
	completeName = ".complete" // the release manifest; written last
	filesName    = ".files.json"
	cachedName   = ".lgs" // the release's lgs, so going back needs no download
)

var (
	// ErrLocked means another install, update or uninstall holds the lock.
	ErrLocked = errors.New("another install or update is running")
	// ErrRestart means bin/lgs was replaced by the release's copy; the
	// caller runs that one instead.
	ErrRestart = errors.New("lgs was replaced")
)

// reached runs after each step of the switch; tests make it fail, to exercise
// the putting back, or end the process there.
var reached = func(step string) error { return nil }

// Installer is one run against one home.
type Installer struct {
	stopped  bool   // a daemon that served the database was stopped
	ended    string // how an earlier restore that had not ended was ended
	owedFrom string // the release that was installed when an older lgs was run

	Home     string       // absolute
	Platform string       // such as darwin-arm64
	Source   fetch.Source // where releases come from
	Repo     string       // owner/name of the repository that publishes releases
	Release  string       // "" for the latest
	Self     string       // path of the running program
	// Restarted says the running program is the one a previous step of this
	// run put in bin/, so it does not replace bin/lgs and restart again.
	Restarted bool
	// DatabaseByCaller says that the lgs that runs this one sees to the
	// database.
	DatabaseByCaller bool
	// Moved are the databases an earlier run copied into this home, whose
	// stores are joined to them if that run did not get so far.
	Moved []string
	// Found are further databases of such a home that no record names: one is
	// taken only where its store names its place in the old home, or this one.
	// Unread are the folders that could not be searched for them, with why.
	Found, Unread []string
	// Unrecorded is why the record of a move could not be read, or nil.
	Unrecorded error
	// MovedFrom is the old home an earlier run copied, or "".
	MovedFrom string
	// warnedBack says that the person has been told that a store which cannot
	// be joined rules out going back.
	warnedBack bool
	// joinedStore is the database whose store this run joined before a backup,
	// and refusedJoin that Centurion would not join it.
	joinedStore string
	refusedJoin bool
	// heldJoin says that a person did not keep the runs of the configured
	// database, and kept what they answered about the runs that were shown.
	heldJoin bool
	kept     map[string]bool
	// saidRefusal says that what to do about a refused join was printed.
	saidRefusal bool
	// unjoined says that the daemon cannot start on the configured database.
	unjoined bool
	// GoOn says to install also when the installed workflows do not pass the
	// check of the release's Centurion. Ask, when set, asks a person that, told
	// what going on does, and reports a yes.
	GoOn bool
	Ask  func(ctx context.Context, does string) bool
	// KeepRuns, when set, asks a person whether to keep the unfinished runs
	// that were just shown, and reports a yes. Nothing else answers it.
	KeepRuns func(ctx context.Context) bool
	// Checked is the release for which that was decided already: Install sets
	// it, and the lgs that is restarted is given it.
	Checked string
	Log     func(format string, args ...any)
	Now     func() time.Time
	// Import, when set, brings an older install's data into the home as part
	// of the transaction.
	Import Import
}

// Import is a step of an install that fills a tool's home. Stage runs after
// every download is verified and before anything installed changes; Commit
// runs with the switch and Undo puts it back; Close ends it either way.
type Import interface {
	// Stage is given the centurion of the release being installed.
	Stage(ctx context.Context, centurion string) error
	// Unlock lets go what Stage holds of the other install, once the copy is
	// in place.
	Unlock()
	// Joins are the databases put in place whose stores still name the old ones.
	Joins() []string
	Commit() error
	Undo() error
	Close()
}

// Result says what an install did.
type Result struct {
	Before  string // the release installed before, or ""
	Release string // the release installed now
	// HandBack says, with ErrRestart, that the caller runs the older lgs, waits
	// for it and calls Settle.
	HandBack bool
	// Program is then the older lgs to run.
	Program string
	// Closing is what the caller says after everything else: the database
	// and the runs that wait.
	Closing []string
}

func (in *Installer) say(format string, args ...any) {
	if in.Log != nil {
		in.Log(format, args...)
	}
}

func (in *Installer) path(parts ...string) string {
	return filepath.Join(append([]string{in.Home}, parts...)...)
}

// Install installs or moves to the release asked for.
func (in *Installer) Install(ctx context.Context) (Result, error) {
	if err := os.MkdirAll(in.path("versions"), 0o755); err != nil {
		return Result{}, fmt.Errorf("create %s: %w", in.path("versions"), err)
	}
	unlock, err := in.lock()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	old, err := manifest.Read(in.Home)
	if err != nil && !errors.Is(err, manifest.ErrNotInstalled) {
		return Result{}, err
	}
	for _, name := range ownFolders {
		if in.foreignFolder(name) {
			return Result{}, fmt.Errorf("%s is a link or a file, not a folder lgs made; nothing was changed", in.path(name))
		}
	}
	if err := in.cleanStaging(); err != nil {
		return Result{}, err
	}
	// Left when a hand over was cut off. The older lgs may be running from it.
	if !in.Restarted {
		if err := ignoreMissing(os.Remove(in.path(olderName))); err != nil {
			return Result{}, err
		}
	}
	j, err := in.readJournal()
	if err != nil {
		return Result{}, err
	}
	if err := in.cleanPartial(slices.Concat(sortedKeys(old.Launchers), sortedKeys(j.Launchers))); err != nil {
		return Result{}, err
	}
	tmp, err := os.MkdirTemp("", "lgs-")
	if err != nil {
		return Result{}, fmt.Errorf("create a temporary directory: %w", err)
	}
	defer os.RemoveAll(tmp)

	m, err := in.releaseManifest(ctx, tmp)
	if err != nil {
		return Result{}, err
	}
	program, err := in.fetchProgram(ctx, m.Release, tmp)
	if err != nil {
		return Result{}, err
	}
	// A release that has no program for this platform is said to be that.
	if _, err := m.For(in.Platform); err != nil {
		return Result{}, err
	}
	// Before anything changes, also lgs itself, unless the lgs that runs or
	// restarted this one has asked already.
	if in.toolsChange(old, m) && !in.DatabaseByCaller && in.Checked != m.Release {
		if err := in.atWork(ctx, old); err != nil {
			changed := "nothing was changed"
			// An lgs from before this has put this one in bin/.
			if in.Restarted {
				if back := in.putProgramBack(old); back != nil {
					changed += in.butItself() + " (" + back.Error() + ")"
				} else {
					changed += ": the old lgs is back in bin/"
				}
			}
			return Result{}, fmt.Errorf("release %s was not installed: %w; %s", m.Release, err, changed)
		}
		if err := in.askUnlessStopped(ctx, old, m, tmp); err != nil {
			if errors.Is(err, ErrNotGoneOn) {
				err = in.cutOff(old, m.Release, err)
			}
			// An lgs from before this check has put this one in bin/.
			if in.Restarted {
				err = errors.Join(err, in.putProgramBack(old))
			}
			return Result{}, err
		}
		in.Checked = m.Release
	}
	// An installed lgs is replaced first, so that a release can change how
	// it is installed. A first install puts it in bin/ with everything else.
	if old.Release != "" && !in.Restarted && !sameContent(program, in.Self) {
		// An older lgs may know nothing of the database: whether it can be put
		// back is found out before it takes over, and it is put back after.
		handBack := false
		if !in.DatabaseByCaller && older(m.Release, old.Release) {
			if handBack, err = in.canGoBack(ctx, old, m); err != nil {
				return Result{}, err
			}
		}
		if handBack {
			p := in.path(olderName)
			if err := atomicfile.Copy(program, p, 0o755); err != nil {
				return Result{}, err
			}
			return Result{HandBack: true, Program: p}, ErrRestart
		}
		if err := in.replaceProgram(program, old); err != nil {
			return Result{}, err
		}
		in.say("replaced lgs with the copy in release %s", m.Release)
		// This lgs does not wait for the older one, so it unlists Forma's
		// folder here, where nothing but the exec follows. Where it waits,
		// Settle does it.
		if in.goingBack(old, m) {
			in.say("If this is cut off, run 'lgs update', then go back again")
			in.unlistFormaHome(m.Release)
		}
		return Result{}, ErrRestart
	}
	assets, err := m.For(in.Platform)
	if err != nil {
		return Result{}, err
	}

	dest := in.path("versions", m.Release)
	stamp, err := json.Marshal(m)
	if err != nil {
		return Result{}, fmt.Errorf("encode the release manifest: %w", err)
	}
	staged := ""
	cached, err := in.cached(dest, stamp)
	if err != nil {
		return Result{}, err
	}
	if cached {
		in.say("release %s is already unpacked", m.Release)
	} else if staged, err = in.stage(ctx, m.Release, assets, program, tmp, stamp); err != nil {
		return Result{}, err
	}
	// Both are no-ops once the staged directory has been renamed.
	defer func() {
		if staged != "" {
			os.RemoveAll(staged)
		}
	}()
	root := dest
	if staged != "" {
		root = staged
	}
	if err := validatePrograms(root, assets); err != nil {
		return Result{}, err
	}
	p, err := in.plan(root, assets, old, program)
	if err != nil {
		return Result{}, err
	}
	if err := in.stageShares(root, assets, p); err != nil {
		return Result{}, err
	}

	if in.Import != nil {
		defer in.Import.Close()
		if err := in.Import.Stage(ctx, filepath.Join(root, "centurion", "bin", "centurion")); err != nil {
			p.dropStagedShares()
			return Result{}, err
		}
	}

	// The database: copied before the programs that would open it change, or,
	// going back, put in place once they have. No daemon starts in between.
	var n need
	// A moved store is joined first: only then does a backup say which
	// Centurion used the database.
	var joined []string
	// Also over data that an uninstall kept, where no release is recorded, and
	// when the same release is installed again after a run that was cut off.
	if !in.DatabaseByCaller && in.Import == nil && !in.goingBack(old, m) {
		joined = in.joinBeforeBackup(ctx, filepath.Join(root, "centurion", "bin", "centurion"), old, m)
	}
	if !in.DatabaseByCaller {
		n, err = in.needs(ctx, m.Release, centurionOf(m, in.Platform), installedCenturionOf(old), in.goingBack(old, m), root)
	}
	// The same release leaves the database as it is, so trying again at a join
	// that is refused backs it up no further.
	if err == nil && n.backup && in.refusedJoin && old.Release == m.Release {
		n.backup = unapplied(in.installedCenturion(ctx, n.databases, "--json", "db", "status"))
	}
	unquiet := func() {}
	backup := ""
	switch {
	case err != nil:
	case n.backup:
		backup, unquiet, err = in.backUp(ctx, n)
		if err != nil {
			unquiet = func() {}
		}
	case n.from != "":
		var release func()
		if n.tool.locks, release, err = in.quiet(ctx, n.databases); err == nil {
			unquiet = release
		} else {
			err = fmt.Errorf("go back to release %s: %w; %s", m.Release, err, in.untouched())
		}
	}
	if err != nil {
		p.dropStagedShares()
		return Result{}, err
	}
	unquiet = sync.OnceFunc(unquiet)
	defer unquiet()

	// Nothing installed has changed up to here: only staging, and the
	// share/.<name>.new copies beside their slots.
	aside := in.path("versions", ".aside-"+m.Release)
	newDir, moved := false, false
	undoDir := func() error {
		var errs []error
		if newDir {
			errs = append(errs, os.RemoveAll(dest))
		}
		if moved {
			errs = append(errs, os.Rename(aside, dest))
		}
		return errors.Join(errs...)
	}
	if staged != "" {
		if _, err := os.Lstat(dest); err == nil {
			if err := os.Rename(dest, aside); err != nil {
				p.dropStagedShares()
				return Result{}, fmt.Errorf("move %s aside: %w", dest, err)
			}
			moved = true
		}
		if err := os.Rename(staged, dest); err != nil {
			p.dropStagedShares()
			return Result{}, errors.Join(fmt.Errorf("move release %s into place: %w", m.Release, err), undoDir())
		}
		newDir = true
	}
	// The installed Centurion is asked before it is replaced.
	approved := in.keepsApprovals(ctx)
	formaBefore := ""
	if approved {
		formaBefore = in.formaBefore(ctx, old, m.Release, tmp)
	}
	previous, err := in.switchTo(ctx, m, assets, p, old, program, tmp)
	if err != nil {
		return Result{}, errors.Join(err, undoDir())
	}
	if n.from != "" {
		// The program may just have been moved, with its release.
		if rest, ok := strings.CutPrefix(n.tool.program, dest+string(filepath.Separator)); ok && moved {
			n.tool.program = filepath.Join(aside, rest)
		} else if rest, ok := strings.CutPrefix(n.tool.program, root+string(filepath.Separator)); ok && newDir {
			n.tool.program = filepath.Join(dest, rest)
		}
		if err := in.restoreDatabase(ctx, n); err != nil {
			return Result{}, fmt.Errorf("release %s is installed, but Centurion's database was not put back: %w; run 'lgs install --release %s' again, or 'lgs update' to return to the newer release", m.Release, err, m.Release)
		}
	}
	unquiet()
	closing := joined
	// Before the backup: until a store belongs to its database, a backup does
	// not say which Centurion used it.
	if !in.DatabaseByCaller {
		further := in.Moved
		if in.Import != nil {
			in.Import.Unlock()
			further = append(further, in.Import.Joins()...)
		}
		closing = append(joined, in.joinStores(ctx, further)...)
	}
	if in.Import != nil && !in.DatabaseByCaller {
		var err error
		if backup, n.databases, err = in.backUpMoved(ctx, m); err != nil {
			closing = append(closing, fmt.Sprintf("release %s is installed, but the copied database is not brought up to date, so its runs cannot be listed yet: %v. Run 'lgs update'", m.Release, err))
		}
	}
	if approved {
		in.carry(ctx, old, m.Release, formaBefore, filepath.Join(tmp, formaNow))
	}
	// The install has succeeded; what is left aside costs only space.
	if err := os.RemoveAll(aside); err != nil {
		in.say("could not remove %s: %v", aside, err)
	}
	in.prune(m.Release, previous)
	in.reportComponents(old, m, assets)
	if backup = cmp.Or(backup, n.unopened); backup != "" && !older(m.Release, old.Release) {
		closing = append(closing, in.openDatabase(ctx, old, m, n.databases, backup)...)
	}
	// With the same Centurion, going back keeps the database as it is.
	if in.refusedJoin && backup != "" && old.Release != "" && in.toolsChange(old, m) {
		// Only what was printed is spoken of.
		way := ""
		switch {
		case in.heldJoin:
			way = ". The way on is to cancel or keep the runs as said above"
		case in.saidRefusal:
			way = ". The way on is to settle the two homes as printed above"
		}
		closing = append(closing, fmt.Sprintf("lgs cannot go back to release %s after this: the backup from before the update, %s, "+
			"was made while the store was not joined%s", old.Release, backup, way))
	}
	if in.stopped {
		closing = append(closing, "Centurion's daemon was running before and is stopped: lgs does not start it again")
	}
	return Result{Before: old.Release, Release: m.Release, Closing: closing}, nil
}

// putProgramBack puts the installed release's own lgs into bin/.
func (in *Installer) putProgramBack(old manifest.Manifest) error {
	kept := in.path("versions", old.Release, cachedName)
	if !isExecutable(kept) {
		return fmt.Errorf("bin/%s is the newer one; the tools are those of release %s", Program, old.Release)
	}
	return in.replaceProgram(kept, old)
}

func (in *Installer) reportComponents(old manifest.Manifest, m release.Manifest, assets []release.Asset) {
	versions := map[string]string{}
	for _, c := range old.Components {
		versions[c.Name] = c.Version
	}
	versions[Program] = old.Release
	versions["forma-explorer"] = old.FormaExplorer
	show := func(name, to string) {
		from := versions[name]
		if from == "" {
			from = "not installed"
		}
		in.say("%s: %s -> %s", name, from, to)
	}
	show(Program, m.Release)
	for _, a := range assets {
		show(a.Component, a.Version)
	}
	show("forma-explorer", m.FormaExplorer)
}

// lock takes the home's lock. Uninstall removes the lock file, so a lock on
// a file that is no longer at its path is taken again.
func (in *Installer) lock() (func(), error) {
	p := in.path(".lock")
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", p, err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, fmt.Errorf("%w in %s", ErrLocked, in.Home)
			}
			return nil, fmt.Errorf("lock %s: %w", p, err)
		}
		held, herr := f.Stat()
		now, nerr := os.Stat(p)
		if herr == nil && nerr == nil && os.SameFile(held, now) {
			return func() { f.Close() }, nil
		}
		f.Close()
	}
}

// cleanPartial removes the temporary files a killed run left beside lgs, the
// named launchers, manifest.json and the journal. It runs under the lock.
func (in *Installer) cleanPartial(launchers []string) error {
	for dir, names := range map[string][]string{
		in.Home:        {manifest.Name, journalName},
		in.path("bin"): append([]string{Program}, launchers...),
	} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			ours := slices.ContainsFunc(names, func(n string) bool { return atomicfile.IsPartial(e.Name(), n) })
			if !ours || !e.Type().IsRegular() {
				continue
			}
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
			in.say("removed %s, left by an earlier run", e.Name())
		}
	}
	return nil
}

// cleanStaging removes directories an interrupted run left in versions/.
// It runs under the lock, so none of them is in use.
func (in *Installer) cleanStaging() error {
	entries, err := os.ReadDir(in.path("versions"))
	if err != nil {
		return fmt.Errorf("read %s: %w", in.path("versions"), err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") || strings.HasPrefix(e.Name(), ".aside-") {
			if err := os.RemoveAll(in.path("versions", e.Name())); err != nil {
				return fmt.Errorf("remove %s: %w", e.Name(), err)
			}
			in.say("removed %s, left by an earlier run", e.Name())
		}
	}
	return nil
}

func (in *Installer) releaseManifest(ctx context.Context, tmp string) (release.Manifest, error) {
	tag := ""
	if in.Release != "" {
		if !release.Safe(in.Release) {
			return release.Manifest{}, fmt.Errorf("bad release name: %s", in.Release)
		}
		tag = "v" + in.Release
	}
	p := filepath.Join(tmp, "release.txt")
	if _, err := in.Source.Fetch(ctx, in.Repo, tag, "release.txt", p); err != nil {
		return release.Manifest{}, err
	}
	f, err := os.Open(p)
	if err != nil {
		return release.Manifest{}, err
	}
	defer f.Close()
	m, err := release.Parse(f)
	if err != nil {
		return release.Manifest{}, err
	}
	if in.Release != "" && in.Release != m.Release {
		return release.Manifest{}, fmt.Errorf("asked for release %s, but the manifest is for %s", in.Release, m.Release)
	}
	return m, nil
}

// fetchProgram checks release.txt against SHA256SUMS and returns a verified
// copy of the release's lgs: the running program, the one kept with the
// unpacked release, or a download.
func (in *Installer) fetchProgram(ctx context.Context, rel, tmp string) (string, error) {
	sumsPath := filepath.Join(tmp, "SHA256SUMS")
	if _, err := in.Source.Fetch(ctx, in.Repo, "v"+rel, "SHA256SUMS", sumsPath); err != nil {
		return "", err
	}
	f, err := os.Open(sumsPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sums, err := release.ParseSums(f)
	if err != nil {
		return "", err
	}
	digest, err := fetch.SHA256(filepath.Join(tmp, "release.txt"))
	if err != nil {
		return "", err
	}
	if digest != sums["release.txt"] {
		return "", errors.New("release.txt checksum mismatch")
	}
	name := Program + "-" + in.Platform
	want, ok := sums[name]
	if !ok {
		return "", fmt.Errorf("release %s has no checksum for %s: refusing to run it", rel, name)
	}
	for _, have := range []string{in.Self, in.path("versions", rel, cachedName)} {
		if d, err := fetch.SHA256(have); err == nil && d == want {
			return have, nil
		}
	}
	p := filepath.Join(tmp, name)
	got, err := in.Source.Fetch(ctx, in.Repo, "v"+rel, name, p)
	if err != nil {
		return "", err
	}
	if got != want {
		return "", fmt.Errorf("checksum mismatch for %s: expected %s, got %s", name, want, got)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		return "", err
	}
	return p, nil
}

// canGoBack looks, before an older lgs takes over, at whether the database
// can be put back once it has installed m, and says whether that is needed.
func (in *Installer) canGoBack(ctx context.Context, old manifest.Manifest, m release.Manifest) (bool, error) {
	n, err := in.needs(ctx, m.Release, centurionOf(m, in.Platform), installedCenturionOf(old), in.goingBack(old, m), "")
	if err != nil || n.from == "" {
		return false, err
	}
	// Centurion at work is refused now, not after the switch.
	_, unlock, err := in.quiet(ctx, n.databases)
	if err != nil {
		return false, fmt.Errorf("go back to release %s: %w; %s", m.Release, err, in.untouched())
	}
	unlock()
	in.owedFrom = old.Release
	return true, nil
}

// goingBack says whether m is older than what is installed, with another
// Centurion.
func (in *Installer) goingBack(old manifest.Manifest, m release.Manifest) bool {
	return old.Release != "" && older(m.Release, old.Release) && installedCenturionOf(old) != centurionOf(m, in.Platform)
}

// replaceProgram puts program in bin/ and records it in manifest.json.
func (in *Installer) replaceProgram(program string, old manifest.Manifest) error {
	sum, err := fetch.SHA256(program)
	if err != nil {
		return err
	}
	j, err := in.readJournal()
	if err != nil {
		return err
	}
	if err := in.checkProgramSlot(old, j, sum); err != nil {
		return err
	}
	if err := os.MkdirAll(in.path("bin"), 0o755); err != nil {
		return err
	}
	if err := atomicfile.Copy(program, in.path("bin", Program), 0o755); err != nil {
		return err
	}
	old.ProgramSHA256 = sum
	return manifest.Write(in.Home, old)
}

// cached reports whether dest holds this release, unchanged since it was
// unpacked. A changed one is downloaded again.
func (in *Installer) cached(dest string, stamp []byte) (bool, error) {
	saved, err := os.ReadFile(filepath.Join(dest, completeName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if string(saved) != string(stamp) {
		return false, fmt.Errorf("the unpacked release in %s differs from the release manifest", dest)
	}
	if problems := verifyFiles(dest); len(problems) > 0 {
		in.say("%s changed since it was unpacked; downloading it again", dest)
		return false, nil
	}
	return true, nil
}

// stage downloads, verifies and unpacks the release beside its place.
func (in *Installer) stage(ctx context.Context, rel string, assets []release.Asset, program, tmp string, stamp []byte) (dir string, err error) {
	staging := in.path("versions", fmt.Sprintf(".staging-%s-%d", rel, os.Getpid()))
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", staging, err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(staging)
		}
	}()
	dl := filepath.Join(tmp, "download")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		return "", err
	}
	for _, a := range assets {
		dir := filepath.Join(staging, a.Component)
		if err := os.Mkdir(dir, 0o755); err != nil {
			return "", err
		}
		if err := in.fetchAsset(ctx, a, dl, dir); err != nil {
			return "", err
		}
		want := "bin"
		if a.Component == release.Workflows {
			want = "share"
		}
		if st, err := os.Stat(filepath.Join(dir, want)); err != nil || !st.IsDir() {
			return "", fmt.Errorf("%s has no %s/ directory", a.File, want)
		}
	}
	if err := atomicfile.Copy(program, filepath.Join(staging, cachedName), 0o755); err != nil {
		return "", err
	}
	if err := writeFiles(staging); err != nil {
		return "", err
	}
	if err := atomicfile.Write(filepath.Join(staging, completeName), stamp, 0o644); err != nil {
		return "", err
	}
	return staging, nil
}

// fetchAsset downloads one component into the folder dl, verifies it and
// unpacks it into dir.
func (in *Installer) fetchAsset(ctx context.Context, a release.Asset, dl, dir string) error {
	p := filepath.Join(dl, a.File)
	// The check before an update may have fetched it.
	if got, err := fetch.SHA256(p); err != nil || got != a.SHA256 {
		in.say("downloading %s %s (%s)", a.Component, a.Version, a.File)
		got, err := in.Source.Fetch(ctx, a.Repo, a.Tag, a.File, p)
		if err != nil {
			return err
		}
		if got != a.SHA256 {
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", a.File, a.SHA256, got)
		}
	}
	if err := unpackFile(p, dir); err != nil {
		return fmt.Errorf("could not unpack %s: %w", a.File, err)
	}
	return nil
}

func unpackFile(p, dir string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return archive.Unpack(f, dir)
}

// programs are what a component must hold in bin/.
var programs = map[string][]string{
	"forma":              {"forma"},
	"planar":             {"planar"},
	"centurion":          {"centurion", "centuriond"},
	"centurion-explorer": {"centurion-explorer"},
	"planar-explorer":    {"planar-explorer"},
}

// required are the programs a release with these components holds, and every
// release holds those of release.Components.
func required(components []string) []string {
	all := slices.Concat(release.Components, components)
	slices.Sort(all)
	var out []string
	for _, c := range slices.Compact(all) {
		for _, p := range programs[c] {
			out = append(out, c+"/bin/"+p)
		}
	}
	return out
}

func validatePrograms(root string, assets []release.Asset) error {
	var components []string
	for _, a := range assets {
		components = append(components, a.Component)
	}
	for _, name := range required(components) {
		if !isExecutable(filepath.Join(root, name)) {
			return fmt.Errorf("release missing executable %s", name)
		}
	}
	return nil
}

// DefaultConfig is Centurion's configuration on a first install.
const DefaultConfig = `# Centurion configuration. lgs writes this file once and never
# overwrites it; edit it freely.

[daemon]
# How long an on-demand centuriond stays up with nothing to do.
# Running work, armed timers and connected Explorer windows keep it up
# regardless.
idle_exit = "5m"
# The database every command and Explorer use by default, relative to this
# directory. The daemon's socket, lock and log sit beside it.
database = "data/centurion.db"

[explorer]
port = 4317
`

// makeHomes creates each tool's home and writes Centurion's configuration
// once. It never changes what is there.
func (in *Installer) makeHomes() error {
	for _, t := range home.Tools {
		if err := os.MkdirAll(in.path(t.Name), 0o755); err != nil {
			return fmt.Errorf("create the %s home: %w", t.Name, err)
		}
	}
	// The folder the workflows of Legatus are granted to run lgs in.
	if err := os.MkdirAll(in.path("work"), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(in.path("centurion", "data"), 0o755); err != nil {
		return err
	}
	p := in.path("centurion", "config.toml")
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, release, err := in.holdConfig(p)
	if err != nil {
		return err
	}
	defer release()
	// Another program may have made it while this one waited.
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return atomicfile.Write(file, []byte(DefaultConfig), 0o644)
}

// prune keeps the current release and the one before it.
func (in *Installer) prune(rel, previous string) {
	entries, err := os.ReadDir(in.path("versions"))
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || n == rel || n == previous || strings.HasPrefix(n, ".") {
			continue
		}
		if err := os.RemoveAll(in.path("versions", n)); err != nil {
			in.say("could not remove old release %s: %v", n, err)
			continue
		}
		in.say("removed old release %s", n)
	}
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

func sameContent(a, b string) bool {
	x, errx := fetch.SHA256(a)
	y, erry := fetch.SHA256(b)
	return errx == nil && erry == nil && x == y
}
