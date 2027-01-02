package migrate

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// storedDatabases are the databases in the Centurion folder of the Legatus home
// that have a store beside them, which alone can belong to another database.
// They are for a copy made by an lgs whose record does not name them. No link
// is followed, and a backup, what a restore set aside and an eval's database
// are none.
func storedDatabases(home string) ([]string, error) {
	folder := filepath.Join(home, "centurion")
	// The folder itself may be a link.
	root, err := filepath.EvalSymlinks(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	err = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		// A file may go while a daemon is at work.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.IsDir() && e.Name() == "backups" {
			return fs.SkipDir
		}
		if !e.Type().IsRegular() {
			return nil
		}
		store, err := os.Lstat(strings.TrimSuffix(p, filepath.Ext(p)) + "-store.db")
		if errors.Is(err, fs.ErrNotExist) || err == nil && !store.Mode().IsRegular() {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		database, err := isSQLite(p)
		if database && !aside(root, rel) {
			out = append(out, filepath.Join(folder, rel))
		}
		return err
	})
	return out, err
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
