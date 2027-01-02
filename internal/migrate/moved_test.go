package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A record of an earlier lgs names no databases to join, so those of the
// Centurion folder that have a store beside them are found, as a move would.
func TestMovedFindsTheDatabasesARecordDoesNotName(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	folder := filepath.Join(home, "centurion")
	put := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, path string) {
		t.Helper()
		if err := os.Symlink(to, path); err != nil {
			t.Fatal(err)
		}
	}
	// pair is a database with its store beside it, under the Centurion folder.
	pair := func(database, store string) {
		put(filepath.Join(folder, database), sqliteHeader)
		put(filepath.Join(folder, store), sqliteHeader)
	}
	pair("data/second.db", "data/second-store.db")
	pair("elsewhere/third.sqlite", "elsewhere/third-store.db")
	// A backup, a folder a restore set aside, an eval's database.
	pair("data/backups/second.db/000001/engine.db", "data/backups/second.db/000001/engine-store.db")
	pair("data/backups/second.db/000002/second.db", "data/backups/second.db/000002/second-store.db")
	pair("evals/one/centurion.db", "evals/one/centurion-store.db")
	put(filepath.Join(folder, "evals/one/bundles/eval/eval_file.lua"), "")
	put(filepath.Join(folder, "evals/one/bundles/eval/main.lua"), `require("centurion.eval")`)
	// No store, no database, and links that may lead out of the folder.
	put(filepath.Join(folder, "data/copy.db"), sqliteHeader)
	put(filepath.Join(folder, "data/notes.db"), "not one")
	put(filepath.Join(folder, "data/notes-store.db"), sqliteHeader)
	put(filepath.Join(outside, "out.db"), sqliteHeader)
	put(filepath.Join(outside, "out-store.db"), sqliteHeader)
	link(filepath.Join(outside, "out.db"), filepath.Join(folder, "data/linked.db"))
	put(filepath.Join(folder, "data/linked-store.db"), sqliteHeader)
	put(filepath.Join(folder, "data/mine.db"), sqliteHeader)
	link(filepath.Join(outside, "out-store.db"), filepath.Join(folder, "data/mine-store.db"))
	link(outside, filepath.Join(folder, "out"))

	if got, unread, err := Found(home); err != nil || got != nil || unread != nil {
		t.Fatal("no move filled this home:", got, unread, err)
	}
	if err := writeRecord(home, Record{From: "/old", Copied: true}); err != nil {
		t.Fatal(err)
	}
	got, unread, err := Found(home)
	want := []string{filepath.Join(folder, "data/second.db"), filepath.Join(folder, "elsewhere/third.sqlite")}
	if err != nil || unread != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %q %q", err, unread, got)
	}
	// One that the record names is not found a second time.
	if err := writeRecord(home, Record{From: "/old", Copied: true, Joins: []string{"data/second.db"}}); err != nil {
		t.Fatal(err)
	}
	if got, _, err = Found(home); err != nil || !slices.Equal(got, want[1:]) {
		t.Fatalf("%v %q", err, got)
	}
	// A folder that cannot be read is named, and the rest is still found.
	closed := filepath.Join(folder, "data/closed")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	got, unread, err = Found(home)
	if err != nil || !slices.Equal(got, want[1:]) || len(unread) != 1 || !strings.Contains(unread[0], closed) {
		t.Fatalf("%v %q %q", err, unread, got)
	}
	// And what the record names stays.
	if moved, err := Moved(home); err != nil || !slices.Equal(moved, want[:1]) {
		t.Fatalf("%v %q", err, moved)
	}
}
