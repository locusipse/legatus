package migrate

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Found are the databases of a moved home that its record does not name: those
// in its Centurion folder with a store beside them, which alone can belong to
// another database. An earlier lgs recorded none. A person may have put copies
// there, so what a store names decides what is taken. No link is followed, and
// a backup and an eval's database are none. unread are the folders that could
// not be searched, with why; the rest is searched all the same.
func Found(home string) (found, unread []string, err error) {
	r, err := ReadRecord(home)
	if err != nil || r == nil || !r.Copied {
		return nil, nil, err
	}
	folder := filepath.Join(home, "centurion")
	recorded := placed(home, r.Joins)
	// The folder itself may be a link.
	root, err := filepath.EvalSymlinks(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, []string{folder + ": " + cause(err)}, nil
	}
	// missed notes the folder under root that could not be searched. A file
	// may go while a daemon is at work, which misses nothing.
	missed := func(at string, err error) {
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		rel, _ := filepath.Rel(root, at)
		said := filepath.Join(folder, rel) + ": " + cause(err)
		if !slices.Contains(unread, said) {
			unread = append(unread, said)
		}
	}
	// The walk goes on past what it cannot read, so it returns no error.
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			missed(p, err)
			return nil
		}
		if e.IsDir() && e.Name() == "backups" {
			return fs.SkipDir
		}
		if !e.Type().IsRegular() {
			return nil
		}
		store, err := os.Lstat(strings.TrimSuffix(p, filepath.Ext(p)) + "-store.db")
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			missed(filepath.Dir(p), err)
			return nil
		}
		if !store.Mode().IsRegular() {
			return nil
		}
		// A file that cannot be read is Centurion's to name, not ours.
		database, err := isSQLite(p)
		if err != nil || !database {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if database := filepath.Join(folder, rel); err == nil && !aside(root, rel) && !slices.Contains(recorded, database) {
			found = append(found, database)
		}
		return nil
	})
	return found, unread, nil
}

// cause is why a file could not be read, without its path.
func cause(err error) string {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err.Error()
	}
	return err.Error()
}

// isSQLite says whether the file at path begins as a SQLite database does.
func isSQLite(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(sqliteHeader))
	_, err = io.ReadFull(f, head)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	return string(head) == sqliteHeader, err
}
