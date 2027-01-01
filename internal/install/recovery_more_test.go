package install

import (
	"context"
	"os"
	"testing"
)

type roImport struct{ f fixture }

func (r roImport) Stage(context.Context, string) error {
	return os.Chmod(r.f.path("versions"), 0o555)
}
func (r roImport) Unlock()         {}
func (r roImport) Joins() []string { return nil }
func (r roImport) Commit() error   { return nil }
func (r roImport) Undo() error     { return nil }
func (r roImport) Close()          { os.Chmod(r.f.path("versions"), 0o755) }

// versions/ cannot be renamed, after everything is staged.
func TestAReleaseThatCannotBeMovedChangesNoDatabase(t *testing.T) {
	f := twoReleases(t)
	write(t, f.path("versions/1/centurion/bin/centurion"), "changed")
	in := f.installer(releaseDir(t, "1", schema("1", 1)))
	in.Import = roImport{f}
	_, err := in.Install(t.Context())
	if err == nil {
		t.Error("no failure")
	}
	f.has(t, "a b")
}
