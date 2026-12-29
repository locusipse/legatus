package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roImport struct{ f fixture }

func (r roImport) Stage(context.Context) error { return os.Chmod(r.f.path("versions"), 0o555) }
func (r roImport) Commit() error               { return nil }
func (r roImport) Undo() error                 { return nil }
func (r roImport) Close()                      { os.Chmod(r.f.path("versions"), 0o755) }

// versions/ cannot be renamed, after everything is staged.
func TestAReleaseThatCannotBeMovedChangesNoDatabase(t *testing.T) {
	f := twoReleases(t)
	write(t, f.path("versions/1/centurion/bin/centurion"), "changed")
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	in.Import = roImport{f}
	_, err := in.Install(t.Context())
	_, jerr := os.Stat(f.path(copiesDir + "/" + restoreName))
	t.Log(err, f.everywhere(t), "journal:", jerr)
	if err == nil || jerr == nil {
		t.Error("no failure, or a journal stays")
	}
	f.has(t, "a b")
}

// A .switch.json left by an install of release 1, then the first update to 2.
func TestACutOffInstallOfTheSameCenturionKeepsGoingBack(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	old := reached
	reached = func(s string) error {
		if s == "launchers" {
			panic("kill")
		}
		return nil
	}
	func() {
		defer func() { recover(); reached = old }()
		f.to(t, "1", schema("1", 1))
	}()
	if _, err := os.Stat(f.path(journalName)); err != nil {
		t.Fatal(err)
	}
	*f.said = nil
	f.install(t, "2", schema("2", 2))
	t.Log(strings.Join(*f.said, "\n"))
	if err := f.to(t, "1", schema("1", 1)); err != nil {
		t.Error("said it was kept for going back, and:", err)
	}
}

// Killed after the older release is installed; the older Centurion opens the
// files (same schema), or the person begins a new database; then update.
func TestAnUpdateWithARestoreOwedKeepsACopy(t *testing.T) {
	f := twoReleases(t)
	killAt(t, "aside-copied", func() error { return f.to(t, "1", schema("1", 1)) })
	for _, p := range []string{engine, store} {
		for _, x := range []string{"", "-wal", "-shm"} {
			os.Rename(f.path(p+x), f.path(p+x)+".mine")
		}
	}
	f.run(t, 1, "n")
	f.install(t, "2", schema("2", 2))
	t.Log(f.everywhere(t))
	if !strings.Contains(strings.Join(f.kept(t, beforeUpdate), ","), "n") {
		t.Error("no copy before the newer Centurion opens it")
	}
}

// A kill that leaves the files staged beside the databases.
func TestStagedFilesDoNotStay(t *testing.T) {
	f := twoReleases(t)
	killAt(t, "staged", func() error { return f.to(t, "1", schema("1", 1)) })
	f.install(t, "2", schema("2", 2))
	if left, _ := filepath.Glob(f.path("centurion/data/*.lgs-restore")); len(left) != 0 {
		t.Errorf("%q", left)
	}
}
