package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Centurion that refuses to read an earlier one's database is not taken to
// say that there are no runs, and what to do is said.
func TestRunsOfADatabaseNotYetOpenedSayWhatToDo(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "centurion")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho 'error: older_database: it was last written by an earlier Centurion' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(root, "lgs")
	if err := os.WriteFile(self, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(program, filepath.Join(bin, "centurion")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	c := &Client{Home: filepath.Join(root, "home"), Self: self}
	_, err := c.unservedRuns(t.Context(), &daemon{database: filepath.Join(root, "db")})
	if err == nil || !strings.Contains(err.Error(), "lgs centurion db migrate") {
		t.Fatal(err)
	}
}
