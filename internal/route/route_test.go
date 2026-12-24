package route

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/locusipse/legatus/internal/manifest"
)

func program(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	self := program(t, filepath.Join(root, "self", "lgts"))
	mine := filepath.Join(root, "mine")
	if err := os.Mkdir(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(mine, "forma")); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	program(t, filepath.Join(home, "bin", "forma"))
	other := program(t, filepath.Join(root, "other", "forma"))
	t.Setenv("PATH", mine+":"+filepath.Join(home, "bin")+":relative:"+filepath.Dir(other))

	t.Run("on PATH, never itself", func(t *testing.T) {
		got, err := Find(home, self, "forma")
		if err != nil || got != other {
			t.Fatalf("%q %v, want %q", got, err, other)
		}
	})
	t.Run("nowhere", func(t *testing.T) {
		if _, err := Find(home, self, "planar"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	})
	t.Run("installed", func(t *testing.T) {
		if err := manifest.Write(home, manifest.Manifest{Release: "1"}); err != nil {
			t.Fatal(err)
		}
		got, err := Find(home, self, "forma")
		if err != nil || got != filepath.Join(home, "bin", "forma") {
			t.Fatalf("%q %v", got, err)
		}
		if _, err := Find(home, self, "planar"); err == nil {
			t.Fatal("a missing launcher was not reported")
		}
	})
}
