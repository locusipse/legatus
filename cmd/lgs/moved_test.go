package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	_ "github.com/ncruces/go-sqlite3/driver"
)

func (m *machine) write(path, content string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

// cutOff marks the record of a copy as one whose run never said its last words.
func (m *machine) cutOff() {
	m.t.Helper()
	path := filepath.Join(m.legatus, "centurion-import.json")
	m.write(path, strings.Replace(m.read(path), `"copied": true,`, `"copied": true,`+"\n  \"untold\": true,", 1))
}

// A copy that was cut off says its last words at the next update, and once.
func TestTheNextUpdateSaysTheLastWordsOfACutCopy(t *testing.T) {
	m := shortMachine(t)
	old := m.oldInstall()
	m.write(filepath.Join(old, "forma-projects.json"), `{"projects":{"app":"/src/app"}}`)
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release, "--copy-from-centurion"), 0, "you may delete it")
	m.cutOff()
	expect(t, m.lgs("update"), 0, "lgs forma project new --name app /src/app", "you may delete it")
	if r := m.lgs("update"); strings.Contains(r.err, "forma project new") {
		t.Fatal(r.err)
	}
}

// A copy cut off between putting it in place and joining its stores has each of
// them joined by the next update.
func TestTheNextUpdateJoinsEveryCopiedDatabase(t *testing.T) {
	m := shortMachine(t)
	m.env = append(m.env, "FAKE_REJOIN=1")
	old := m.oldInstall()
	names := []string{"centurion.db", "second.db"}
	for _, name := range names {
		path := filepath.Join(old, "data", name)
		db, err := sql.Open("sqlite3", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("CREATE TABLE t(v TEXT)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		m.write(path+".remembered", path+"\n")
	}
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release, "--copy-from-centurion"), 0)
	data := filepath.Join(m.legatus, "centurion", "data")
	// As the cut left them: in their new place, naming the old one.
	for _, name := range names {
		m.write(filepath.Join(data, name+".remembered"), filepath.Join(old, "data", name)+"\n")
	}
	expect(t, m.lgs("update"), 0)
	for _, name := range names {
		if got := strings.TrimSpace(m.read(filepath.Join(data, name+".remembered"))); got != filepath.Join(data, name) {
			t.Errorf("the store of %s belongs to %s", name, got)
		}
	}
}
