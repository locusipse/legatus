package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRefusesWhatLgtsDidNotWrite(t *testing.T) {
	for _, tc := range []struct{ name, body, err string }{
		{"another program's", `{"format": 1, "release": "1"}`, "not written by lgts"},
		{"another format", `{"format": 2, "product": "legatus"}`, "format 2"},
		{"not JSON", `nonsense`, "parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, Name), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Read(home); err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want %q", err, tc.err)
			}
		})
	}
	if _, err := Read(t.TempDir()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("got %v, want ErrNotInstalled", err)
	}
}

func TestWriteNeverWritesNull(t *testing.T) {
	home := t.TempDir()
	if err := Write(home, Manifest{Release: "1", Components: []Component{{Name: "a"}}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, Name))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "null") {
		t.Fatalf("manifest.json:\n%s", data)
	}
	m, err := Read(home)
	if err != nil || m.Release != "1" || m.Product != Product {
		t.Fatalf("%+v %v", m, err)
	}
}
