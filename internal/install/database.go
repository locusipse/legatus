package install

// An older Centurion refuses a database that a newer one has opened. So before
// an update starts a release with another Centurion, lgs copies the engine's
// database and Centurion's store, and going back to a release that cannot open
// them puts that copy in their place. What stands there then is set aside
// first. lgs removes no copy.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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
	// restoreName says which copy is being put in place, until it is.
	restoreName = "restore.json"

	beforeUpdate = "before-update"
	setAside     = "set-aside"
)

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

// databases are the engine's database and Centurion's store of this install,
// named as Centurion names them.
type databases struct{ Engine, Store string }

func (in *Installer) databases() (databases, error) {
	d := databases{Engine: os.Getenv("CENTURION_DATABASE"), Store: os.Getenv("CENTURION_STORE")}
	var err error
	if d.Engine == "" {
		d.Engine, err = service.Database(in.path("centurion"))
	} else if d.Engine != ":memory:" {
		d.Engine, err = filepath.Abs(d.Engine)
	}
	if err != nil {
		return d, err
	}
	if d.Store == "" {
		d.Store = strings.TrimSuffix(d.Engine, filepath.Ext(d.Engine)) + "-store.db"
	} else if d.Store, err = filepath.Abs(d.Store); err != nil {
		return d, err
	}
	return d, nil
}

func (d databases) byCopy() [][2]string {
	return [][2]string{{engineCopy, d.Engine}, {storeCopy, d.Store}}
}

func (d databases) present() bool { return isFile(d.Engine) || isFile(d.Store) }

// copyMeta is what a finished copy says of itself.
type copyMeta struct {
	Format  int    `json:"format"`
	Release string `json:"release"` // the release that last used these files
	Kind    string `json:"kind"`
	Made    string `json:"made"`
}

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

// makeCopy copies the databases as they are, as those release last used, and
// returns the folder of the copy. Nothing is left of one that fails.
func (in *Installer) makeCopy(ctx context.Context, d databases, rel, kind string) (dir string, err error) {
	root := in.path(copiesDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	in.dropUnfinished()
	var need uint64
	for _, f := range d.byCopy() {
		for _, p := range []string{f[1], f[1] + "-wal"} {
			if st, err := os.Stat(p); err == nil {
				need += uint64(st.Size())
			}
		}
	}
	need += need/10 + 1<<20
	free, err := freeSpace(root)
	if err != nil {
		return "", fmt.Errorf("find the free space of %s: %w", root, err)
	}
	if free < need {
		return "", fmt.Errorf("a copy of Centurion's database needs %d MB, and %s has %d MB free", need>>20+1, root, free>>20)
	}
	now := time.Now
	if in.Now != nil {
		now = in.Now
	}
	made := now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if dir, err = os.MkdirTemp(root, "copy-"+strings.ReplaceAll(made[:19], ":", "")+"-"+rel+"-"+kind+"-"); err != nil {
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
	meta, err := json.Marshal(copyMeta{Format: 1, Release: rel, Kind: kind, Made: made})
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
	return service.Set{
		Centurion: in.path("centurion"),
		CLI:       in.path("current", "centurion", "bin", "centurion"),
	}.Quiet(ctx, d.Engine)
}

// opens says why the Centurion whose program is centurion cannot open these
// databases, or "". It is tried on copies of its own, thrown away after.
func (in *Installer) opens(ctx context.Context, centurion string, d databases) (why string, err error) {
	tmp, err := os.MkdirTemp("", "lgs-opens-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	db, store := filepath.Join(tmp, "centurion.db"), filepath.Join(tmp, "centurion-store.db")
	for _, f := range [][2]string{{d.Engine, db}, {d.Store, store}} {
		if isFile(f[0]) {
			if err := sqlitecheck.Copy(ctx, f[0], f[1]); err != nil {
				return "", err
			}
		}
	}
	ask := func(args ...string) (int, string, error) {
		ctx, cancel := context.WithTimeout(ctx, versionWait)
		defer cancel()
		cmd := exec.CommandContext(ctx, centurion, append([]string{"--daemon", "never", "--database", db}, args...)...)
		cmd.WaitDelay = time.Second
		cmd.Env = append(in.centurionEnv(), "CENTURION_HOME="+tmp, "CENTURION_STORE="+store)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return exit.ExitCode(), strings.TrimSpace(string(out)), nil
		}
		return 0, strings.TrimSpace(string(out)), err
	}
	if isFile(db) {
		if code, said, err := ask("db", "status"); err != nil || code != 0 {
			return said, err
		}
	}
	if isFile(store) {
		// No run has this identifier: the answer is that nothing is recorded,
		// with status 1, unless the store is refused, with status 2.
		if code, said, err := ask("plan", "show", "00000000-0000-0000-0000-000000000000"); err != nil || code > 1 {
			return said, err
		}
	}
	return "", nil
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

// changesCenturion says whether release m has another Centurion than the
// installed one.
func changesCenturion(old manifest.Manifest, m release.Manifest, platform string) bool {
	assets, err := m.For(platform)
	if err != nil {
		return true
	}
	for _, c := range old.Components {
		if c.Name == "centurion" {
			return !slices.ContainsFunc(assets, func(a release.Asset) bool { return a.Component == c.Name && a.Version == c.Version })
		}
	}
	return true
}

// keepDatabase copies the databases before an update to another Centurion,
// with the daemon stopped. The returned release lets a daemon start again.
func (in *Installer) keepDatabase(ctx context.Context, old manifest.Manifest, m release.Manifest) (release func(), err error) {
	release = func() {}
	if old.Release == "" || !older(old.Release, m.Release) || !changesCenturion(old, m, in.Platform) {
		return release, nil
	}
	d, err := in.databases()
	if err != nil || !d.present() {
		return release, err
	}
	if release, err = in.quiet(ctx, d); err != nil {
		return nil, fmt.Errorf("copy Centurion's database before the update: %w; nothing was changed", err)
	}
	dir, err := in.makeCopy(ctx, d, old.Release, beforeUpdate)
	if err != nil {
		release()
		return nil, fmt.Errorf("copy Centurion's database before the update: %w; nothing was changed", err)
	}
	all, _ := in.copies()
	in.say("kept Centurion's database as release %s left it in %s, for going back; %s holds %d cop(ies), which lgs does not remove",
		old.Release, dir, in.path(copiesDir), len(all))
	return release, nil
}

// restore is the journal of putting a copy in place.
type restore struct {
	To        string    `json:"to"`
	Copy      string    `json:"copy"`
	Aside     string    `json:"aside"`
	Databases databases `json:"databases"`
}

// goBack makes the databases ones that the older release target, whose
// programs are under root, can open. A release that opens them as they are
// keeps them. Otherwise they are set aside and the copy made before the update
// from target takes their place; without such a copy nothing is changed and
// the reason is said. undo puts back what was set aside.
func (in *Installer) goBack(ctx context.Context, old manifest.Manifest, target, root string) (undo func() error, err error) {
	undo = func() error { return nil }
	d, err := in.databases()
	if err != nil || !d.present() {
		return undo, err
	}
	centurion := filepath.Join(root, "centurion", "bin", "centurion")
	why, err := in.opens(ctx, centurion, d)
	if err != nil {
		return undo, fmt.Errorf("find whether release %s opens Centurion's database: %w; nothing was changed", target, err)
	}
	if why == "" {
		return undo, nil
	}
	refused := fmt.Errorf("release %s cannot open Centurion's database (%s), and %s holds no copy that it can open; nothing was changed", target, why, in.path(copiesDir))
	all, err := in.copies()
	if err != nil {
		return undo, err
	}
	var from *copied
	for i, c := range all {
		if c.Kind != beforeUpdate || c.Release != target {
			continue
		}
		w, err := in.opens(ctx, centurion, databases{filepath.Join(c.dir, engineCopy), filepath.Join(c.dir, storeCopy)})
		if err == nil && w == "" {
			from = &all[i]
			break
		}
	}
	if from == nil {
		return undo, refused
	}
	unlock, err := in.quiet(ctx, d)
	if err != nil {
		return undo, fmt.Errorf("go back to release %s: %w; nothing was changed", target, err)
	}
	defer unlock()
	aside, err := in.makeCopy(ctx, d, old.Release, setAside)
	if err != nil {
		return undo, fmt.Errorf("set Centurion's database aside: %w; nothing was changed", err)
	}
	if err := reached("aside-copied"); err != nil {
		return undo, err
	}
	j := restore{To: target, Copy: from.dir, Aside: aside, Databases: d}
	if err := in.put(j); err != nil {
		return undo, err
	}
	in.say("Centurion's database is now as it was before the update from release %s (copied %s).", target, from.Made[:19]+"Z")
	in.say("What was run since is not shown there. It is kept in %s, which lgs does not remove.", aside)
	in.say("A run that was open at that update is open again, also one that has ended since: look at what it did before you answer it.")
	return func() error {
		unlock, err := in.quiet(ctx, d)
		if err != nil {
			return fmt.Errorf("put Centurion's database back from %s: %w", aside, err)
		}
		defer unlock()
		return in.put(restore{To: old.Release, Copy: aside, Aside: aside, Databases: d})
	}, nil
}

// put writes the journal of j, puts its copy in place and removes the journal.
func (in *Installer) put(j restore) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	journal := in.path(copiesDir, restoreName)
	if err := atomicfile.Write(journal, data, 0o600); err != nil {
		return err
	}
	if err := reached("restoring"); err != nil {
		return err
	}
	for _, f := range j.Databases.byCopy() {
		// A write-ahead log of the file that goes would be read into the one
		// that comes.
		for _, p := range []string{f[1] + "-wal", f[1] + "-shm"} {
			if err := ignoreMissing(os.Remove(p)); err != nil {
				return err
			}
		}
		src := filepath.Join(j.Copy, f[0])
		if isFile(src) {
			err = atomicfile.Copy(src, f[1], 0o600)
		} else {
			err = ignoreMissing(os.Remove(f[1]))
		}
		if err != nil {
			return fmt.Errorf("put %s in place of %s: %w", src, f[1], err)
		}
		if err := reached("restored"); err != nil {
			return err
		}
	}
	return os.Remove(journal)
}

// finishRestore ends what a run that died left of putting a copy in place.
func (in *Installer) finishRestore(ctx context.Context) error {
	data, err := os.ReadFile(in.path(copiesDir, restoreName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var j restore
	if json.Unmarshal(data, &j) != nil || !filepath.IsAbs(j.Databases.Engine) || !isFile(filepath.Join(j.Copy, metaName)) {
		return fmt.Errorf("%s cannot be read; put the files of the copy it names in place by hand, then remove it", in.path(copiesDir, restoreName))
	}
	unlock, err := in.quiet(ctx, j.Databases)
	if err != nil {
		return fmt.Errorf("finish putting back Centurion's database: %w", err)
	}
	defer unlock()
	if err := in.put(j); err != nil {
		return err
	}
	in.say("finished putting back Centurion's database from %s; what stood there is in %s", j.Copy, j.Aside)
	return nil
}
