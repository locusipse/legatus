package migrate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// entry is one folder, file or link the copy holds.
type entry struct {
	rel   string // place in the Centurion home
	src   string // where it is read
	link  string // what a link is written as
	mode  fs.FileMode
	size  int64
	mtime time.Time
}

// walk collects what is copied from the old install.
type walk struct {
	m        *Import
	database string // the configured database, relative to the old install, or ""
	entries  []entry
	skipped  []string // not copied, and why
	kept     []string // links that still lead out of the old install
	held     []string // kept links that lead into it all the same
}

// inventory lists what is copied, names what is not, and names the links that
// are kept and lead out of the old install. database is the configured
// database relative to the old install, or "".
//
// A link within the old install stays a link, led to the new place. A link
// out of it is replaced by what it leads to when that is data or settings:
// config.toml, data, a database, or the way to the configured one.
func (m *Import) inventory(database string) (*walk, error) {
	w := &walk{m: m, database: database}
	if err := w.dir(m.Old.Dir, "", nil); err != nil {
		return nil, err
	}
	// A database read through a link brings its write-ahead log from beside
	// its target, which replaces one left beside the link.
	outside := map[string]bool{}
	for _, e := range w.entries {
		if !within(e.src, m.Old.Dir) {
			outside[e.rel] = true
		}
	}
	w.entries = slices.DeleteFunc(w.entries, func(e entry) bool { return outside[e.rel] && within(e.src, m.Old.Dir) })
	return w, nil
}

// dir adds what the folder at src holds, as rel. followed are the targets of
// the links that led here.
func (w *walk) dir(src, rel string, followed []string) error {
	children, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, d := range children {
		p, name := filepath.Join(src, d.Name()), filepath.Join(rel, d.Name())
		if rel == "" {
			why, isState := ctrnState[name]
			if isState {
				w.skipped = append(w.skipped, p+" ("+why+")")
			}
			if isState || slices.Contains(programs, name) {
				continue
			}
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			err = w.link(p, name, info, followed)
		} else {
			err = w.add(p, name, info, followed)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *walk) add(src, rel string, info fs.FileInfo, followed []string) error {
	mode := info.Mode()
	switch {
	// What a daemon makes again: its socket, its locks, shared memory.
	case mode&fs.ModeSocket != 0 || daemonLock(src) || strings.HasSuffix(src, "-shm"):
	case mode.IsDir():
		w.entries = append(w.entries, entry{rel: rel, src: src, mode: mode})
		return w.dir(src, rel, followed)
	case mode.IsRegular():
		w.entries = append(w.entries, entry{rel: rel, src: src, mode: mode, size: info.Size(), mtime: info.ModTime()})
	default:
		w.skipped = append(w.skipped, src+" (not a file, folder or link)")
	}
	return nil
}

func databaseName(p string) bool {
	ext := filepath.Ext(p)
	return ext == ".db" || ext == ".sqlite" || ext == ".sqlite3"
}

func (w *walk) link(p, rel string, info fs.FileInfo, followed []string) error {
	text, err := os.Readlink(p)
	if err != nil {
		return err
	}
	isDatabase := databaseName(rel) || rel == w.database
	needed := rel == "config.toml" || rel == "data" || isDatabase || (w.database != "" && within(w.database, rel))
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		if needed {
			return fmt.Errorf("%s is a link to %s, which cannot be read; fix or remove it: %w", p, text, err)
		}
		w.skipped = append(w.skipped, p+" (a link to nothing)")
		return nil
	}
	lexical := text
	if !filepath.IsAbs(text) {
		lexical = filepath.Join(filepath.Dir(p), text)
	}
	add := func(to string) {
		w.entries = append(w.entries, entry{rel: rel, src: p, link: to, mode: info.Mode()})
	}
	// A relative link inside a folder that is being copied whole stays.
	if n := len(followed); n > 0 && !filepath.IsAbs(text) && within(lexical, followed[n-1]) && within(target, followed[n-1]) {
		add(text)
		return nil
	}
	// config.toml is always copied as a file: its paths are rewritten.
	if rel != "config.toml" {
		// A link written into a copied place follows the copy, even when
		// that place is itself a link out of the old install.
		if !needed && !within(target, w.m.Old.Dir) && w.m.copied(lexical) {
			if !filepath.IsAbs(text) && len(followed) == 0 {
				add(text)
				return nil
			}
			moved, _ := w.m.movedTo(lexical)
			add(moved)
			return nil
		}
		if within(target, w.m.Old.Dir) {
			under, err := filepath.Rel(w.m.Old.Dir, target)
			if err != nil {
				return err
			}
			top, _, _ := strings.Cut(under, string(filepath.Separator))
			if slices.Contains(programs, top) && !slices.Contains([]string{"bin", "share", "current"}, top) {
				w.skipped = append(w.skipped, p+" (a link into the old programs)")
				return nil
			}
			// A relative link between two copied places still holds.
			if !filepath.IsAbs(text) && len(followed) == 0 && within(lexical, w.m.Old.Dir) {
				add(text)
				return nil
			}
			moved, ok := w.m.movedTo(lexical)
			if !ok {
				moved, _ = w.m.movedTo(target)
			}
			add(moved)
			return nil
		}
		if !needed {
			add(lexical)
			// within took the target for one outside; spelled otherwise it may
			// be in the old install, which the link then still needs.
			if inside(target, w.m.Old.Dir) {
				w.held = append(w.held, w.m.path("centurion", rel)+" -> "+lexical)
			} else {
				w.kept = append(w.kept, p+" -> "+lexical)
			}
			return nil
		}
	}

	home := resolve(w.m.Home)
	if inside(w.m.Old.Dir, target) || inside(home, target) || inside(target, home) {
		return fmt.Errorf("%s leads to %s, which holds an install; it cannot be copied", p, target)
	}
	for _, f := range followed {
		if within(f, target) {
			return fmt.Errorf("%s leads back to %s; the links make a loop", p, target)
		}
	}
	st, err := os.Stat(target)
	if err != nil {
		return err
	}
	if st.IsDir() {
		w.entries = append(w.entries, entry{rel: rel, src: target, mode: st.Mode()})
		return w.dir(target, rel, append(slices.Clone(followed), target))
	}
	if err := w.add(target, rel, st, followed); err != nil {
		return err
	}
	if !isDatabase {
		return nil
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		side, err := os.Lstat(target + suffix)
		if err == nil && side.Mode().IsRegular() {
			err = w.add(target+suffix, rel+suffix, side, followed)
		} else if os.IsNotExist(err) {
			err = nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copied says whether p is written as a path of the old install that the
// copy holds.
func (m *Import) copied(p string) bool {
	for _, old := range m.olds() {
		under, err := filepath.Rel(old, p)
		if err != nil || under == "." || !within(p, old) {
			continue
		}
		top, _, _ := strings.Cut(under, string(filepath.Separator))
		_, state := ctrnState[top]
		return !state && !slices.Contains(programs, top)
	}
	return false
}

// moved is where a path into the old install is in the new one.
func (m *Import) movedTo(p string) (string, bool) {
	for _, mv := range m.moves() {
		if within(p, mv.from) {
			return mv.to + strings.TrimPrefix(p, mv.from), true
		}
	}
	return p, false
}
