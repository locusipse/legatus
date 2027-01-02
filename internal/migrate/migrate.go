// Package migrate copies the data and settings of an install under
// ~/.centurion into the Centurion home of an lgs install.
//
// The old folder is only read. The copy is made beside its place, checked,
// and put there in one rename, so a failure leaves both sides as they were.
package migrate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/sqlitecheck"
	"github.com/locusipse/legatus/internal/textual"
)

const (
	// RecordName is the file in the Legatus home that says what was decided
	// about an old install, so it is asked once.
	RecordName  = "centurion-import.json"
	stagingName = ".centurion-staging"
	asideName   = ".centurion-aside"
	// spare is the room asked for beyond the size of what is copied.
	spare = 64 << 20
)

// programs are the entries of an old install that are not data or settings.
var programs = []string{"bin", "share", "current", "versions", "manifest.json", ".lock", "run", "tools", "commands"}

// ctrnState is what ctrn kept beside the data, and why it is not copied.
var ctrnState = map[string]string{
	"ctrn.json":           "ctrn's own port and project settings; lgs has none",
	"forma-projects.json": "ctrn's list of Forma projects; the commands to have them here follow",
	"forma-projects.lock": "the lock of that list",
}

// Hooks for tests: freeBytes reports the room on the disk of dir, and step
// runs before each step and may fail it.
var (
	freeBytes = func(dir string) (uint64, error) {
		var st syscall.Statfs_t
		if err := syscall.Statfs(dir, &st); err != nil {
			return 0, err
		}
		return uint64(st.Bavail) * uint64(st.Bsize), nil
	}
	step = func(string) error { return nil }
)

// steps are the names step is called with, in order.
var steps = []string{"stop", "lock", "room", "copy", "config", "databases", "unchanged", "runs", "switch", "record", "place", "placed"}

// Record is the content of RecordName.
type Record struct {
	From   string `json:"from"`
	Copied bool   `json:"copied"`
	At     string `json:"at"`
	// Untold means the run that copied has not said its last words, and Needs
	// are what of the new install led into the old one.
	Untold bool     `json:"untold,omitempty"`
	Needs  []string `json:"needs,omitempty"`
	// Joins are the copied databases, under the Centurion home, whose stores
	// are to belong to them there.
	Joins []string `json:"joins,omitempty"`
}

// ReadRecord returns the record in the Legatus home, or nil. A record that
// says copied while the copy is still in its staging folder is of a run that
// ended before the copy was in place, and counts as none.
func ReadRecord(home string) (*Record, error) {
	r, err := readRecord(home)
	if err == nil && r != nil && unplaced(home, r) {
		return nil, nil
	}
	return r, err
}

func unplaced(home string, r *Record) bool {
	_, err := os.Lstat(filepath.Join(home, stagingName))
	return r.Copied && err == nil
}

func readRecord(home string) (*Record, error) {
	data, err := os.ReadFile(filepath.Join(home, RecordName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Join(home, RecordName), err)
	}
	return &r, nil
}

// Old is an install found under the user's ~/.centurion.
type Old struct {
	Path string // ~/.centurion
	Dir  string // the folder it names, with links followed
}

// Find returns the old install of the user, or nil. A ~/.centurion that leads
// into the Legatus home, such as the link lgs suggests, is not one.
func Find(user, home string) (*Old, error) {
	path := filepath.Join(user, ".centurion")
	dir, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look at %s: %w", path, err)
	}
	real := resolve(home)
	itself := sameFolder(dir, real)
	// The link lgs suggests leads to this install's own Centurion home.
	if inside(dir, resolve(filepath.Join(home, "centurion"))) {
		return nil, nil
	}
	found := false
	for _, name := range []string{"manifest.json", "config.toml", "data", "tools"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	if itself {
		if _, err := manifest.Read(dir); err == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("the Legatus home %s is the old install %s, which holds data; choose another LEGATUS_HOME", home, path)
	}
	if inside(real, dir) {
		return nil, fmt.Errorf("the Legatus home %s is inside the old install %s; choose another LEGATUS_HOME", home, path)
	}
	return &Old{Path: path, Dir: dir}, nil
}

func sameFolder(a, b string) bool {
	x, errx := os.Stat(a)
	y, erry := os.Stat(b)
	return errx == nil && erry == nil && os.SameFile(x, y)
}

// resolve follows the links of the part of p that exists.
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if d := filepath.Dir(p); d != p {
		return filepath.Join(resolve(d), filepath.Base(p))
	}
	return p
}

// inside reports whether p is the folder dir or lies in it, however the two are
// spelled, by walking up from p, which may not be there yet.
func inside(p, dir string) bool {
	for !sameFolder(p, dir) {
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
	return true
}

// within compares the text of two paths, for those that are read as written.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// HoldsData says whether the Centurion home dir holds anything but folders
// and the configuration lgs writes, so a copy must not replace it.
func HoldsData(dir, defaultConfig string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == dir {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() {
			return err
		}
		if p == filepath.Join(dir, "config.toml") {
			data, err := os.ReadFile(p)
			if err != nil || string(data) == defaultConfig {
				return err
			}
		}
		found = true
		return filepath.SkipAll
	})
	return found, err
}

// Import is one run's decision about an old install: to copy it, or to start
// empty. Stage prepares, Commit puts it in place, and Close ends the run.
type Import struct {
	Old  Old
	Home string // the Legatus home
	// Copy says to copy; without it only the decision is recorded.
	Copy bool
	// Sessions are further folders where ctrn recorded viewers.
	Sessions []string
	// DefaultConfig is the config.toml lgs writes, which holds no data.
	DefaultConfig string
	Say           func(format string, args ...any)

	locks     []*os.File
	committed bool
	moved     bool // the Centurion home was moved aside
	placed    bool // the copy was moved into place
	recorded  bool
	previous  []byte   // the record before this run
	needs     []string // what of the new install still leads into the old one
	joins     []string // the copied databases whose stores may name the old ones, under the Centurion home
}

func (m *Import) say(format string, args ...any) {
	if m.Say != nil {
		m.Say(format, args...)
	}
}

func (m *Import) path(parts ...string) string {
	return filepath.Join(append([]string{m.Home}, parts...)...)
}

// Stage stops the services of the old install, checks there is room, and
// copies and checks its data beside the new Centurion home.
func (m *Import) Stage(ctx context.Context, centurion string) error {
	if err := m.clean(); err != nil {
		return err
	}
	if !m.Copy {
		return nil
	}
	if err := m.empty(); err != nil {
		return err
	}
	database, outside, err := m.database()
	if err != nil {
		return err
	}
	if err := m.named(); err != nil {
		return err
	}
	if err := m.storeNamed(database); err != nil {
		return err
	}
	if err := step("stop"); err != nil {
		return err
	}
	if err := m.stop(ctx); err != nil {
		var running *service.Unfinished
		if errors.As(err, &running) {
			return m.daemonRuns(database, running)
		}
		return fmt.Errorf("the services of %s must stop before it is copied: %w", m.Old.Path, err)
	}
	if err := step("lock"); err != nil {
		return err
	}
	if err := m.lock(); err != nil {
		return err
	}
	found, err := m.inventory(database)
	if err != nil {
		return fmt.Errorf("read %s: %w", m.Old.Path, err)
	}
	before := found.entries
	if err := step("room"); err != nil {
		return err
	}
	var need uint64
	for _, e := range before {
		need += uint64(e.size)
	}
	free, err := freeBytes(m.Home)
	if err != nil {
		return fmt.Errorf("find the room in %s: %w", m.Home, err)
	}
	if free < need+spare {
		return fmt.Errorf("not enough room in %s: the copy needs %d MB and %d MB are free", m.Home, (need+spare)>>20, free>>20)
	}
	if err := step("copy"); err != nil {
		return err
	}
	staging := m.path(stagingName)
	if err := m.copy(staging, before); err != nil {
		return fmt.Errorf("copy %s: %w", m.Old.Path, err)
	}
	if err := step("config"); err != nil {
		return err
	}
	if err := m.rewrite(filepath.Join(staging, "config.toml")); err != nil {
		return err
	}
	if err := step("databases"); err != nil {
		return err
	}
	databases, err := m.check(ctx, staging, before)
	if err != nil {
		return err
	}
	if err := step("unchanged"); err != nil {
		return err
	}
	after, err := m.inventory(database)
	if err != nil {
		return fmt.Errorf("read %s again: %w", m.Old.Path, err)
	}
	if !slices.Equal(before, after.entries) {
		return fmt.Errorf("%s changed while it was copied; stop whatever writes there and run again", m.Old.Path)
	}
	if err := step("runs"); err != nil {
		return err
	}
	if err := m.finished(ctx, centurion, staging, database, databases); err != nil {
		return err
	}
	for _, s := range found.skipped {
		m.say("not copied: %s", s)
	}
	if left := m.programFolders(); len(left) > 0 {
		m.say("not copied, as the old programs: %s in %s; save any file of your own there before you delete it",
			strings.Join(left, ", "), m.Old.Path)
	}
	m.needs = found.held
	named, err := m.namesOld(filepath.Join(staging, "config.toml"))
	if err != nil {
		return err
	}
	m.needs = append(m.needs, named...)
	for _, s := range found.kept {
		m.say("kept as a link out of the old install: %s", s)
	}
	if outside != "" {
		m.say("the database %s is outside the old install: it is not copied or checked, and the new install uses the same file", outside)
	}
	return nil
}

// programFolders are the folders of the old install that are not copied and
// could hold a file the person put there.
func (m *Import) programFolders() []string {
	var out []string
	for _, name := range []string{"bin", "share", "versions", "tools", "commands"} {
		if st, err := os.Lstat(filepath.Join(m.Old.Dir, name)); err == nil && st.IsDir() {
			out = append(out, name)
		}
	}
	return out
}

// database returns the configured database relative to the old install, or,
// for one outside it, its path as outside. It refuses a path that would name
// another file, or still the old one, after the copy.
func (m *Import) database() (rel, outside string, err error) {
	db, err := service.Database(m.Old.Dir)
	if err != nil {
		return "", "", err
	}
	setting, err := service.DatabaseSetting(m.Old.Dir)
	if err != nil {
		return "", "", err
	}
	if setting != "" && !filepath.IsAbs(setting) && !filepath.IsLocal(setting) {
		return "", "", fmt.Errorf("[daemon] database %q in config.toml leads out of %s by a relative path, which would name another file "+
			"after the copy; write it as an absolute path and run again", setting, m.Old.Path)
	}
	for _, old := range m.olds() {
		if within(db, old) {
			rel, err = filepath.Rel(old, db)
			return rel, "", err
		}
	}
	if inside(resolve(db), m.Old.Dir) {
		return "", "", fmt.Errorf("[daemon] database %s in config.toml reaches into %s by another path, which the copy would not rewrite; "+
			"write it as a path under %s and run again", db, m.Old.Path, m.Old.Path)
	}
	return "", db, nil
}

// empty refuses when the Centurion home has data of its own.
func (m *Import) empty() error {
	held, err := HoldsData(m.path("centurion"), m.DefaultConfig)
	if err != nil {
		return err
	}
	if held {
		return fmt.Errorf("%s already holds data; nothing was copied over it", m.path("centurion"))
	}
	return nil
}

// stop asks the old install's services to stop, each by its own command.
func (m *Import) stop(ctx context.Context) error {
	set := service.Set{
		Centurion: m.Old.Dir, CLI: m.oldCLI(),
		Sessions: append([]string{filepath.Join(m.Old.Dir, "run", "ctrn")}, m.Sessions...),
	}
	return set.Stop(ctx, "", func(s service.Service) { m.say("stopped %s of the old install (pid %d)", s.Name, s.PID) })
}

// lock shares every daemon lock of the old install, and of its configured
// database, until Close: nothing runs now, and no daemon can start.
func (m *Import) lock() error {
	db, err := service.Database(m.Old.Dir)
	if err != nil {
		return err
	}
	paths := []string{db + ".serve.lock", db + ".centuriond.lock"}
	roots := []string{m.Old.Dir}
	// A linked data folder is not walked from the old install.
	if data := resolve(filepath.Join(m.Old.Dir, "data")); !within(data, m.Old.Dir) {
		roots = append(roots, data)
	}
	for _, root := range roots {
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return filepath.SkipAll
			}
			if err == nil && !d.IsDir() && daemonLock(p) {
				paths = append(paths, p)
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		f, held, err := service.Share(p)
		if err != nil {
			return err
		}
		if held {
			database := strings.TrimSuffix(strings.TrimSuffix(p, ".serve.lock"), ".centuriond.lock")
			return fmt.Errorf("a service or run of the old install still holds %s; when nothing is at work, stop its daemon with "+
				"'%s serve stop --database %s' and run this again. %s", p, m.command(), textual.ShellWord(database), m.oldAlone())
		}
		if f != nil {
			m.locks = append(m.locks, f)
		}
	}
	return nil
}

func daemonLock(p string) bool {
	return strings.HasSuffix(p, ".serve.lock") || strings.HasSuffix(p, ".centuriond.lock")
}

// olds are the spellings of the old install's path.
func (m *Import) olds() []string {
	return slices.Compact([]string{m.Old.Path, m.Old.Dir})
}

// copy makes dst hold the entries. Folders get their permissions last, so a
// read-only one can be filled.
func (m *Import) copy(dst string, entries []entry) error {
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		out := filepath.Join(dst, e.rel)
		switch {
		case e.mode.IsDir():
			if err := os.Mkdir(out, 0o700); err != nil {
				return err
			}
		case e.mode&fs.ModeSymlink != 0:
			if err := os.Symlink(e.link, out); err != nil {
				return err
			}
		default:
			if err := copyFile(e.src, out, e.mode.Perm()); err != nil {
				return err
			}
		}
	}
	for _, e := range slices.Backward(entries) {
		if e.mode.IsDir() {
			if err := os.Chmod(filepath.Join(dst, e.rel), e.mode.Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(from, to string, perm fs.FileMode) (err error) {
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s: %w", from, err)
	}
	if err := out.Chmod(perm); err != nil {
		return err
	}
	return out.Sync()
}

// moves says where each path of the old install is now: its programs are in
// the Legatus home, everything else in the Centurion home.
func (m *Import) moves() []move {
	var out []move
	for _, old := range m.olds() {
		for _, p := range []string{"bin", "share", "current"} {
			out = append(out, move{filepath.Join(old, p), m.path(p)})
		}
	}
	for _, old := range m.olds() {
		out = append(out, move{old, m.path("centurion")})
	}
	return out
}

type move struct{ from, to string }

// rewrite changes the absolute paths into the old install in config.toml to
// their new places, and keeps everything else.
func (m *Import) rewrite(config string) error {
	data, err := os.ReadFile(config)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text, changed := rewritePaths(string(data), m.moves())
	if !changed {
		return nil
	}
	if strings.ContainsAny(m.Home, "\"'\\\n") {
		return fmt.Errorf("cannot write the path %s into config.toml; choose a LEGATUS_HOME without quotes or backslashes", m.Home)
	}
	info, err := os.Stat(config)
	if err != nil {
		return err
	}
	return atomicfile.Write(config, []byte(text), info.Mode().Perm())
}

// rewritePaths moves each path that stands whole, or starts a longer one. The
// first move that matches wins.
func rewritePaths(text string, moves []move) (string, bool) {
	const before, after = "\"' \t=", "/\"' \t\r\n#"
	var b strings.Builder
	changed := false
next:
	for i := 0; i < len(text); {
		if i == 0 || strings.IndexByte(before, text[i-1]) >= 0 {
			for _, mv := range moves {
				end := i + len(mv.from)
				if strings.HasPrefix(text[i:], mv.from) && (end == len(text) || strings.IndexByte(after, text[end]) >= 0) {
					b.WriteString(mv.to)
					i, changed = end, true
					continue next
				}
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String(), changed
}

// quotedPath is an absolute path written as a string of config.toml.
var quotedPath = regexp.MustCompile(`"(/[^"]*)"|'(/[^']*)'`)

// namesOld are the settings of the copied config.toml that still lead into the
// old install: rewrite moves what is written as its path, and this finds what is
// spelled another way.
func (m *Import) namesOld(config string) ([]string, error) {
	data, err := os.ReadFile(config)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var named []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, found := range quotedPath.FindAllStringSubmatch(line, -1) {
			if path := found[1] + found[2]; inside(resolve(path), m.Old.Dir) {
				named = append(named, "config.toml names "+path)
			}
		}
	}
	return named, err
}

const sqliteHeader = "SQLite format 3\x00"

// check runs an integrity check on every copied database, and names them.
func (m *Import) check(ctx context.Context, staging string, entries []entry) (databases []string, err error) {
	for _, e := range entries {
		if !e.mode.IsRegular() || e.size == 0 {
			continue
		}
		p := filepath.Join(staging, e.rel)
		head := make([]byte, len(sqliteHeader))
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		n, err := io.ReadFull(f, head)
		f.Close()
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		if string(head[:n]) != sqliteHeader {
			if databaseName(e.rel) {
				return nil, fmt.Errorf("%s is damaged: it is not a SQLite database", filepath.Join(m.Old.Dir, e.rel))
			}
			continue
		}
		if err := sqlitecheck.Check(ctx, p); err != nil {
			return nil, fmt.Errorf("the copy of %s does not pass its check: %w", filepath.Join(m.Old.Dir, e.rel), err)
		}
		// Opening it may have made a shared-memory file.
		if err := os.Remove(p + "-shm"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		m.say("checked %s", e.rel)
		databases = append(databases, e.rel)
	}
	return databases, nil
}

// Commit records the decision and puts the copy in place of the Centurion
// home, which holds no data. The record comes first: until the staging folder
// is renamed it does not count, and from then on the copy is recognised.
func (m *Import) Commit() error {
	if m.Copy {
		if err := step("switch"); err != nil {
			return err
		}
		if err := m.empty(); err != nil {
			return err
		}
	}
	if err := step("record"); err != nil {
		return err
	}
	previous, err := os.ReadFile(m.path(RecordName))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	m.previous = previous
	record := Record{From: m.Old.Path, Copied: m.Copy, At: time.Now().UTC().Format(time.RFC3339), Untold: m.Copy, Needs: m.needs, Joins: m.joins}
	if err := writeRecord(m.Home, record); err != nil {
		return err
	}
	m.recorded = true
	if m.Copy {
		if err := step("place"); err != nil {
			return err
		}
		to := m.path("centurion")
		if _, err := os.Lstat(to); err == nil {
			if err := os.Rename(to, m.path(asideName)); err != nil {
				return err
			}
			m.moved = true
		}
		if err := os.Rename(m.path(stagingName), to); err != nil {
			return err
		}
		m.placed = true
		if err := step("placed"); err != nil {
			return err
		}
	}
	m.committed = true
	return nil
}

// Undo puts back what Commit changed.
func (m *Import) Undo() error {
	var errs []error
	if m.placed {
		errs = append(errs, os.Rename(m.path("centurion"), m.path(stagingName)))
		m.placed = false
	}
	if m.moved {
		errs = append(errs, os.Rename(m.path(asideName), m.path("centurion")))
		m.moved = false
	}
	if m.recorded {
		if m.previous != nil {
			errs = append(errs, atomicfile.Write(m.path(RecordName), m.previous, 0o644))
		} else {
			errs = append(errs, os.Remove(m.path(RecordName)))
		}
		m.recorded = false
	}
	m.committed = false
	return errors.Join(errs...)
}

func writeRecord(home string, r Record) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(home, RecordName), append(data, '\n'), 0o644)
}

// Close removes what the run staged and lets the old install's locks go.
// After a successful Commit it says where the old folder is.
func (m *Import) Close() {
	done := m.committed
	if m.Copy {
		if err := m.clean(); err != nil {
			m.say("%v", err)
		}
		if done {
			if err := m.lastWords(); err != nil {
				m.say("%v", err)
			}
		}
	}
	m.Unlock()
}

// Unlock lets go of the old install's daemon locks.
func (m *Import) Unlock() {
	for _, f := range m.locks {
		f.Close()
	}
	m.locks = nil
}

// Joins are the copied databases whose stores may still name the old ones, at
// their new places.
func (m *Import) Joins() []string { return placed(m.Home, m.joins) }

// placed are the databases rel of the Centurion home of the Legatus home.
func placed(home string, rel []string) []string {
	var out []string
	for _, r := range rel {
		out = append(out, filepath.Join(home, "centurion", r))
	}
	return out
}

// Moved are the databases a copy put into the Legatus home, as its record holds
// them and as they are found there, so that every later install joins what a
// cut run or an earlier lgs did not.
func Moved(home string) ([]string, error) {
	r, err := ReadRecord(home)
	if err != nil || r == nil || !r.Copied {
		return nil, err
	}
	found, err := storedDatabases(home)
	if err != nil {
		return nil, fmt.Errorf("look for the databases of %s: %w", filepath.Join(home, "centurion"), err)
	}
	out := placed(home, r.Joins)
	for _, database := range found {
		if !slices.Contains(out, database) {
			out = append(out, database)
		}
	}
	return out, nil
}

// MovedFrom is the old home an earlier run copied into home, or "".
func MovedFrom(home string) (string, error) {
	r, err := ReadRecord(home)
	if err != nil || r == nil || !r.Copied {
		return "", err
	}
	return r.From, nil
}

// Tell says the last words of a copy whose run was cut off before it said them.
func Tell(old Old, home string, say func(format string, args ...any)) error {
	r, err := ReadRecord(home)
	if err != nil || r == nil || !r.Untold {
		return err
	}
	m := &Import{Old: old, Home: home, Say: say, needs: r.Needs}
	return m.lastWords()
}

// lastWords says what was copied and what is left to do, and records that it
// was said.
func (m *Import) lastWords() error {
	m.say("copied the data and settings of %s into %s", m.Old.Path, m.path("centurion"))
	m.sayProjects()
	set := os.Getenv("CENTURION_HOME")
	exported := set != "" && inside(resolve(set), m.Old.Dir)
	if exported {
		m.say("do not delete the old folder: CENTURION_HOME is set to %s, so the tools still use it", set)
	}
	if len(m.needs) > 0 {
		var needs []string
		for _, s := range m.needs {
			needs = append(needs, textual.Line(s, 16*textual.MaxName))
		}
		m.say("do not delete the old folder: the new install still leads into it. Change what follows before you delete %s:\n  %s",
			m.Old.Path, strings.Join(needs, "\n  "))
	}
	if !exported && len(m.needs) == 0 {
		m.say("paths stored inside databases still name the old folder; it was not changed, and you may delete it once you are satisfied: %s", m.Old.Path)
	}
	r, err := readRecord(m.Home)
	if err != nil || r == nil {
		return err
	}
	r.Untold, r.Needs = false, nil
	return writeRecord(m.Home, *r)
}

// sayProjects names the command that makes each of ctrn's Forma projects one of
// this install's.
func (m *Import) sayProjects() {
	data, err := os.ReadFile(filepath.Join(m.Old.Dir, "forma-projects.json"))
	if err != nil {
		return
	}
	var list struct{ Projects map[string]string }
	if err := json.Unmarshal(data, &list); err != nil {
		m.say("ctrn's list of Forma projects, %s, cannot be read: %v", filepath.Join(m.Old.Path, "forma-projects.json"), err)
		return
	}
	var commands []string
	for _, name := range slices.Sorted(maps.Keys(list.Projects)) {
		dir := list.Projects[name]
		if textual.Plain(name) && textual.Plain(dir) {
			// Forma takes a repository's name from its folder, and not every
			// folder's name is one: it is given.
			commands = append(commands, "  lgs forma project new --name "+textual.ShellWord(name)+
				" --as "+textual.ShellWord(repositoryName(filepath.Base(dir)))+" "+textual.ShellWord(dir))
		}
	}
	if len(commands) > 0 {
		m.say("Forma's projects did not come along. For each, run this; its project starts with a new graph, and a graph/ folder in the repository stays as it is:\n%s", strings.Join(commands, "\n"))
	}
}

// repositoryName is folder as a name Forma takes: letters, digits, dots,
// dashes and underscores, and not starting with a dot or dash.
func repositoryName(folder string) string {
	name := strings.TrimLeft(unnameable.ReplaceAllString(folder, "-"), ".-")
	return cmp.Or(name, "repository")
}

var unnameable = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// clean removes what an interrupted run left. It runs under the home's lock.
func (m *Import) clean() error {
	// A record that does not count yet goes before the staging folder that
	// says so.
	r, err := readRecord(m.Home)
	if err != nil {
		return err
	}
	if r != nil && unplaced(m.Home, r) {
		if err := os.Remove(m.path(RecordName)); err != nil {
			return err
		}
	}
	for _, name := range []string{stagingName, asideName} {
		p := m.path(name)
		// A copied folder may be read-only.
		filepath.WalkDir(p, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return nil
}
