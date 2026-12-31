package install

// An older Centurion refuses a database that a newer one has opened, and a newer
// one may change what is stored without changing its schema. So before a release
// with another Centurion than the one that last opened them, lgs copies the
// engine's database and Centurion's store, and going back to an older release
// with another Centurion switches to that release first and then puts the copy
// made for its Centurion in their place.
//
// The rule that every change to this file keeps: no database or store file is
// replaced or removed unless what it holds is in a whole, checked copy that the
// person was told about, whatever was killed before. put is the one place that
// replaces or removes them; it makes that copy itself, of what stands at that
// moment. A copy records the files and the Centurion it is of, and is only put
// back there. Every failure leaves the databases as they were, or as the older
// release is to have them; a journal says which while neither is so. lgs removes
// no copy.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/sqlitecheck"
)

const (
	// copiesDir is the folder of the home that holds the copies. Uninstall
	// keeps it, as it keeps the data.
	copiesDir = "centurion-copies"
	// metaName is written last: a folder without it is a copy that did not
	// finish.
	metaName = "copy.json"
	// restoreName is the journal of putting a copy in place, while that is owed.
	restoreName = "restore.json"
	// openerName says which release last opened the databases, after uninstall.
	openerName = "opened.json"

	beforeUpdate = "before-update"
	setAside     = "set-aside"
	// cutOff is a copy made after a run was killed while it switched: the newer
	// release may have opened what it holds, so it is never put back by lgs.
	cutOff = "after-a-cut-off-update"
)

// staging ends the name of a file written beside a database, to replace it.
const staging = ".lgs-restore"

// The names of the two databases in a copy.
const (
	engineCopy = "engine.db"
	storeCopy  = "store.db"
)

// freeSpace is how many bytes may still be written where dir is. A test
// replaces it.
var freeSpace = func(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:unconvert // the types differ by platform
}

// databases are the engine's database and Centurion's store: the files, links
// followed, and the name a daemon's locks go by.
type databases struct {
	Engine string `json:"engine"`
	Store  string `json:"store"`
	Lock   string `json:"lock"`
}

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
	store := os.Getenv("CENTURION_STORE")
	if store == "" {
		store = strings.TrimSuffix(engine, filepath.Ext(engine)) + "-store.db"
	} else if store, err = filepath.Abs(store); err != nil {
		return databases{}, err
	}
	d := databases{Lock: engine}
	if d.Engine, err = atomicfile.Target(engine); err != nil {
		return d, err
	}
	d.Store, err = atomicfile.Target(store)
	return d, err
}

func (d databases) byCopy() [][2]string {
	return [][2]string{{engineCopy, d.Engine}, {storeCopy, d.Store}}
}

func (d databases) present() bool { return isFile(d.Engine) || isFile(d.Store) }

// size is how many bytes the files and their write-ahead logs hold, with room
// to spare.
func size(paths ...string) uint64 {
	var n uint64
	for _, p := range paths {
		for _, f := range []string{p, p + "-wal"} {
			if st, err := os.Stat(f); err == nil {
				n += uint64(st.Size())
			}
		}
	}
	return n + n/10 + 1<<20
}

func room(dir string, need uint64) error {
	free, err := freeSpace(dir)
	if err != nil {
		return fmt.Errorf("find the free space of %s: %w", dir, err)
	}
	if free < need {
		return fmt.Errorf("no room: Centurion's database needs %d MB more, and %s has %d MB free", need>>20+1, dir, free>>20)
	}
	return nil
}

// An opener is a release that opened the databases, and its Centurion.
type opener struct {
	Release   string `json:"release"`
	Centurion string `json:"centurion"`
}

// copyMeta is what a finished copy says of itself.
type copyMeta struct {
	opener
	Format int    `json:"format"`
	Kind   string `json:"kind"`
	Made   string `json:"made"`
	Engine string `json:"engine"`
	Store  string `json:"store"`
}

func (c copyMeta) of(d databases) bool { return c.Engine == d.Engine && c.Store == d.Store }

type copied struct {
	copyMeta
	dir string
}

// copies are the finished copies, the newest first.
func (in *Installer) copies() ([]copied, error) {
	entries, err := os.ReadDir(in.path(copiesDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []copied
	for _, e := range entries {
		dir := in.path(copiesDir, e.Name())
		data, err := os.ReadFile(filepath.Join(dir, metaName))
		c := copied{dir: dir}
		if err == nil && json.Unmarshal(data, &c.copyMeta) == nil && c.Format == 1 {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b copied) int { return strings.Compare(b.Made, a.Made) })
	return out, nil
}

// dropUnfinished removes the folders of copies that did not finish: they were
// never used, and what they were being made from is still there.
func (in *Installer) dropUnfinished() {
	entries, _ := os.ReadDir(in.path(copiesDir))
	for _, e := range entries {
		dir := in.path(copiesDir, e.Name())
		if e.IsDir() && strings.HasPrefix(e.Name(), "copy-") {
			if _, err := os.Lstat(filepath.Join(dir, metaName)); errors.Is(err, fs.ErrNotExist) {
				os.RemoveAll(dir)
			}
		}
	}
}

// makeCopy copies the databases as they are, checks the copy and returns its
// folder. Nothing is left of one that fails.
func (in *Installer) makeCopy(ctx context.Context, d databases, last opener, kind string) (dir string, err error) {
	root := in.path(copiesDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	in.dropUnfinished()
	if err := room(root, size(d.Engine, d.Store)); err != nil {
		return "", err
	}
	now := time.Now
	if in.Now != nil {
		now = in.Now
	}
	made := now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	name := last.Release
	if name == "" {
		name = "unknown"
	}
	if dir, err = os.MkdirTemp(root, "copy-"+strings.ReplaceAll(made[:19], ":", "")+"-"+name+"-"+kind+"-"); err != nil {
		return "", err
	}
	defer func() {
		// A test's error stands for a kill, which leaves the folder.
		if err != nil && !errors.Is(err, errKilled) {
			os.RemoveAll(dir)
		}
	}()
	for _, f := range d.byCopy() {
		if !isFile(f[1]) {
			continue
		}
		dst := filepath.Join(dir, f[0])
		if err := sqlitecheck.Copy(ctx, f[1], dst); err != nil {
			return dir, err
		}
		if err := sqlitecheck.Check(ctx, dst); err != nil {
			return dir, fmt.Errorf("the copy of %s: %w", f[1], err)
		}
		if err := reached("copy"); err != nil {
			return dir, err
		}
	}
	meta, err := json.Marshal(copyMeta{opener: last, Format: 1, Kind: kind, Made: made, Engine: d.Engine, Store: d.Store})
	if err != nil {
		return dir, err
	}
	return dir, atomicfile.Write(filepath.Join(dir, metaName), meta, 0o600)
}

// errKilled marks an error a test injects for a process that dies.
var errKilled = errors.New("killed")

// quiet stops this install's daemon when it is not at work and keeps the
// database unwritten until release is called.
func (in *Installer) quiet(ctx context.Context, d databases) (release func(), err error) {
	served, _ := service.Locked(d.Lock + ".serve.lock")
	release, err = service.Set{
		Centurion: in.path("centurion"),
		CLI:       in.path("current", "centurion", "bin", "centurion"),
	}.Quiet(ctx, d.Lock)
	if err == nil && served {
		in.stopped = true
		in.say("stopped Centurion's daemon, which was running")
	}
	return release, err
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

// installed is the release of manifest old and its Centurion.
func installed(old manifest.Manifest) (opener, bool) {
	for _, c := range old.Components {
		if c.Name == "centurion" {
			return opener{old.Release, c.Version}, true
		}
	}
	return opener{}, false
}

// lastOpener is the release that last opened the databases, or false when
// nothing says: the installed one, else what uninstall wrote down.
func (in *Installer) lastOpener(old manifest.Manifest) (opener, bool) {
	if old.Release != "" {
		return installed(old)
	}
	var o opener
	data, err := os.ReadFile(in.path(copiesDir, openerName))
	return o, err == nil && json.Unmarshal(data, &o) == nil && o.Release != ""
}

func (in *Installer) writeJSON(name string, v any) error {
	if err := os.MkdirAll(in.path(copiesDir), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicfile.Write(in.path(copiesDir, name), data, 0o600)
}

func (in *Installer) remove(name string) {
	if err := ignoreMissing(os.Remove(in.path(copiesDir, name))); err != nil {
		in.say("could not remove %s: %v", in.path(copiesDir, name), err)
	}
}

// restore is the journal of putting a copy in place once the older release is
// switched in.
type restore struct {
	// From is what the databases are of while nothing is replaced, and To what
	// Copy is of.
	From      opener    `json:"from"`
	To        opener    `json:"to"`
	Copy      string    `json:"copy"`
	Databases databases `json:"databases"`
	// Aside is what stood before the first file was replaced, once that is
	// about to happen: the databases may then be part one and part the other.
	Aside string `json:"aside,omitempty"`
}

func (in *Installer) pending() (*restore, error) {
	data, err := os.ReadFile(in.path(copiesDir, restoreName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j restore
	if json.Unmarshal(data, &j) != nil || !filepath.IsAbs(j.Databases.Engine) || !isFile(filepath.Join(j.Copy, metaName)) {
		return nil, fmt.Errorf("%s cannot be read; see %s, then remove it", in.path(copiesDir, restoreName), takingUp)
	}
	return &j, nil
}

// What the databases need before and after release m is installed: keep is to
// copy them first, take to put a copy in place once it is installed. A restore
// that another release was owed is given up first.
type need struct {
	databases databases
	keep      *opener
	take      *restore
}

func (in *Installer) needs(ctx context.Context, old manifest.Manifest, m release.Manifest) (need, error) {
	var n need
	d, err := in.databases()
	if err != nil {
		return n, err
	}
	n.databases = d
	// What a killed run staged beside the databases; the copy it came from stays.
	for _, f := range d.byCopy() {
		if err := ignoreMissing(os.Remove(f[1] + staging)); err != nil {
			return n, err
		}
	}
	if home, err := service.Database(in.path("centurion")); err == nil && home != d.Lock {
		in.say("CENTURION_DATABASE names %s, not the database of this install, %s: what is copied or put back is the named one", d.Lock, home)
	}
	target := centurionOf(m, in.Platform)
	j, err := in.pending()
	if err != nil {
		return n, err
	}
	last, known := in.lastOpener(old)
	// While a restore was owed, the database may have been replaced by hand.
	owed := j != nil
	switch {
	case j != nil && j.To.Centurion == target:
		n.databases, n.take = j.Databases, j
		return n, nil
	case j != nil:
		if last, err = in.settle(ctx, target); err != nil {
			return n, err
		}
		known = true
	}
	if !d.present() || known && last.Centurion == target && !owed {
		return n, nil
	}
	if !known || last.Centurion == target || !older(m.Release, last.Release) {
		n.keep = &last
		return n, nil
	}
	all, err := in.copies()
	if err != nil {
		return n, err
	}
	other := ""
	for _, c := range all {
		if c.Kind != beforeUpdate || c.Centurion != target {
			continue
		}
		if !c.of(d) {
			other = fmt.Sprintf(" (%s is of %s)", c.dir, c.Engine)
			continue
		}
		n.take = &restore{From: last, To: opener{m.Release, target}, Copy: c.dir, Databases: d}
		return n, room(filepath.Dir(d.Engine), size(filepath.Join(c.dir, engineCopy), filepath.Join(c.dir, storeCopy)))
	}
	return n, fmt.Errorf("release %s has another Centurion than the one that last opened Centurion's database, and %s holds no copy of %s made for it%s; nothing was changed. To begin it with an empty database, move that file aside yourself",
		m.Release, in.path(copiesDir), d.Engine, other)
}

// keepDatabase copies the databases before a release with another Centurion,
// with the daemon stopped. The returned release lets a daemon start again.
func (in *Installer) keepDatabase(ctx context.Context, d databases, last opener) (release func(), dir, kind string, err error) {
	refused := func(err error) error {
		self := ""
		if in.Restarted {
			self = " but lgs itself, which is already the new one"
		}
		return fmt.Errorf("copy Centurion's database before the update: %w; nothing was changed%s", err, self)
	}
	if release, err = in.quiet(ctx, d); err != nil {
		return nil, "", "", refused(err)
	}
	// A switch that was killed, to another Centurion than the databases are of
	// or to one it does not name, may have let that one open them.
	use := "for going back"
	kind = beforeUpdate
	if isFile(in.path(journalName)) {
		j, err := in.readJournal()
		if err != nil || len(j.Centurions) == 0 || slices.ContainsFunc(j.Centurions, func(c string) bool { return c != last.Centurion }) {
			kind, use = cutOff, "but not for going back: an earlier install was cut off, and the newer Centurion may have opened it"
		}
	}
	dir, err = in.makeCopy(ctx, d, last, kind)
	if err != nil {
		release()
		return nil, "", "", refused(err)
	}
	all, _ := in.copies()
	many := "1 copy"
	if len(all) > 1 {
		many = fmt.Sprintf("%d copies", len(all))
	}
	in.say("kept Centurion's database as it was in %s, %s; %s holds %s, which lgs does not remove",
		dir, use, in.path(copiesDir), many)
	return release, dir, kind, nil
}

// put replaces the databases by those of the copy from, under locks the caller
// holds. What stands is copied first and named; the new files are written
// beside, and only then are the old ones and their write-ahead logs removed.
func (in *Installer) put(ctx context.Context, j *restore, from string) error {
	d := j.Databases
	aside := ""
	if d.present() {
		var err error
		// Labelled with the newer Centurion, which opens whatever stands.
		if aside, err = in.makeCopy(ctx, d, j.From, setAside); err != nil {
			return fmt.Errorf("set aside what stands in %s: %w", d.Engine, err)
		}
		in.say("what stands in %s now is kept in %s, which lgs does not remove", d.Engine, aside)
	}
	if err := reached("aside-copied"); err != nil {
		return err
	}
	var staged []string
	drop := func() {
		for _, p := range staged {
			os.Remove(p)
		}
	}
	for _, f := range d.byCopy() {
		if src := filepath.Join(from, f[0]); isFile(src) {
			staged = append(staged, f[1]+staging)
			if err := atomicfile.Copy(src, f[1]+staging, 0o600); err != nil {
				drop()
				return fmt.Errorf("write %s beside %s: %w; the databases are as they were", src, f[1], err)
			}
		}
	}
	if err := reached("staged"); err != nil {
		return err
	}
	if j.Aside == "" {
		j.Aside = aside
	}
	if err := in.writeJSON(restoreName, j); err != nil {
		drop()
		return err
	}
	if err := reached("restoring"); err != nil {
		return err
	}
	for _, f := range d.byCopy() {
		// A write-ahead log of the file that goes would be read into the one
		// that comes.
		for _, p := range []string{f[1] + "-wal", f[1] + "-shm"} {
			if err := ignoreMissing(os.Remove(p)); err != nil {
				return err
			}
		}
		var err error
		if isFile(filepath.Join(from, f[0])) {
			err = os.Rename(f[1]+staging, f[1])
		} else {
			err = ignoreMissing(os.Remove(f[1]))
		}
		if err != nil {
			return fmt.Errorf("replace %s: %w; it is kept in %s", f[1], err, aside)
		}
		if err := reached("restored"); err != nil {
			return err
		}
	}
	if from == j.Copy {
		in.remove(restoreName)
		return nil
	}
	// The databases are of From again. The journal stays to say so until a
	// switch succeeds: manifest.json may name the older release.
	j.Aside = ""
	return in.writeJSON(restoreName, j)
}

// settle ends a restore that is owed, for the Centurion that stands or is about
// to be installed: for the one of the copy it puts the copy in place; for
// another it puts back what stood, if any file was replaced, and keeps the
// journal. It returns what the databases then are of.
func (in *Installer) settle(ctx context.Context, centurion string) (opener, error) {
	j, err := in.pending()
	if err != nil || j == nil {
		return opener{}, err
	}
	from, then := j.Copy, j.To
	if j.To.Centurion != centurion {
		from, then = j.Aside, j.From
		if j.Aside == "" {
			return then, nil
		}
	}
	unlock, err := in.quiet(ctx, j.Databases)
	if err != nil {
		return then, err
	}
	defer unlock()
	if err := in.put(ctx, j, from); err != nil {
		return then, err
	}
	if from == j.Copy {
		in.wentBack(j)
	}
	return then, nil
}

func (in *Installer) wentBack(j *restore) {
	in.say("Centurion's database is now as it was before the update from release %s. What was run since is not shown: %s says how to get at it.", j.To.Release, takingUp)
	in.say("A run that was open at that update is open again, also one that has ended since: look at what it did before you answer it.")
}

// takingUp is where the steps are that take up a set-aside copy.
const takingUp = "https://github.com/locusipse/legatus/blob/main/docs/install.md#taking-up-what-was-set-aside"

// Settle ends what going back owes once an older lgs has installed, or failed
// to: with its release installed the copy is put in place; else nothing is.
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
	now, _ := installed(old)
	last, err := in.settle(ctx, now.Centurion)
	if err != nil {
		// bin/lgs may be an older one that knows nothing of this.
		return fmt.Errorf("release %s is installed, but Centurion's database was not put back: %w; run 'lgs update', then go back again", old.Release, err)
	}
	// The release the databases are of stayed: nothing is owed.
	if last.Centurion == now.Centurion {
		in.remove(restoreName)
	}
	return nil
}

// announce names what was set aside of the installed Centurion's runs, which
// are not shown.
func (in *Installer) announce(old manifest.Manifest) {
	now, ok := installed(old)
	d, err := in.databases()
	if !ok || err != nil {
		return
	}
	all, err := in.copies()
	if err != nil {
		return
	}
	for _, c := range all {
		if c.Kind == setAside && c.Centurion == now.Centurion && c.of(d) {
			in.say("runs that were set aside when going back are in %s and are not shown: %s says how to get at them", c.dir, takingUp)
		}
	}
}
