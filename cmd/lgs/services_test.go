package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	services "github.com/locusipse/legatus/internal/faketools"
)

// shortMachine is a machine whose sockets fit in a unix socket path.
func shortMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	dir, err := os.MkdirTemp("/tmp", "lg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	m.legatus = filepath.Join(dir, "h")
	m.env = append(m.env, "LEGATUS_HOME="+m.legatus)
	return m
}

// oldInstall writes an install under ~/.centurion with a fake centurion.
func (m *machine) oldInstall() string {
	m.t.Helper()
	old := filepath.Join(m.user, ".centurion")
	for name, content := range map[string]string{
		"config.toml":   "[daemon]\ndatabase = \"" + old + "/data/centurion.db\"\n",
		"data/notes":    "mine",
		"bin/centurion": services.Script("cli"),
		"ctrn.json":     "{}",
	} {
		p := filepath.Join(old, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			m.t.Fatal(err)
		}
	}
	return old
}

func (m *machine) read(path string) string {
	m.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		m.t.Fatal(err)
	}
	return string(data)
}

func TestAnOldInstallWithoutATerminal(t *testing.T) {
	m := newMachine(t)
	old := m.oldInstall()
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release), 1, "found an install at "+old, "--copy-from-centurion", "--fresh", "Nothing was changed")
	if _, err := os.Lstat(m.legatus); err == nil {
		t.Fatal("something was changed")
	}
	expect(t, m.bootstrap("--from-dir", m.release, "--copy-from-centurion", "--fresh"), 2, "exclude each other")
}

func TestCopyFromCenturion(t *testing.T) {
	m := newMachine(t)
	old := m.oldInstall()
	config := m.read(filepath.Join(old, "config.toml"))
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release, "--copy-from-centurion"), 0,
		"copied the data and settings", "not copied: "+old+"/ctrn.json", "you may delete it")
	notes := filepath.Join(m.legatus, "centurion", "data", "notes")
	if m.read(notes) != "mine" || m.read(filepath.Join(old, "config.toml")) != config {
		t.Fatal("wrong copy")
	}
	if got := m.read(filepath.Join(m.legatus, "centurion", "config.toml")); !strings.Contains(got, m.legatus+"/centurion/data/centurion.db") {
		t.Fatal(got)
	}

	// A second run keeps what is newer, asked or not.
	if err := os.WriteFile(notes, []byte("newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("install", "--from-dir", m.release), 0, "not copied again")
	expect(t, m.lgs("install", "--from-dir", m.release, "--copy-from-centurion"), 0, "not copied again")
	if m.read(notes) != "newer" {
		t.Fatal("overwritten")
	}
}

func TestFreshBesideAnOldInstall(t *testing.T) {
	m := newMachine(t)
	old := m.oldInstall()
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release, "--fresh"), 0, "installed release 1")
	if _, err := os.Lstat(filepath.Join(m.legatus, "centurion", "data", "notes")); err == nil {
		t.Fatal("copied")
	}
	expect(t, m.lgs("install", "--from-dir", m.release), 0)
	if m.read(filepath.Join(old, "data", "notes")) != "mine" {
		t.Fatal("the old install changed")
	}
}

func TestCopyWithNoOldInstall(t *testing.T) {
	m := newMachine(t)
	m.publish("1", fake.Standard("1"))
	expect(t, m.bootstrap("--from-dir", m.release, "--copy-from-centurion"), 1, "there is no install")
}

func TestPsAndStopReachTheViewersLaunchersStart(t *testing.T) {
	m := shortMachine(t)
	c := fake.Standard("1")
	viewer := services.Script("viewer")
	c["forma"]["bin/forma"] = "#!/bin/sh\ncase \"${1:-}\" in --version) echo forma; exit ;; serve) ;; *) echo \"CTRN_CONTROL=${CTRN_CONTROL:-}\"; exit ;; esac\n" +
		strings.TrimPrefix(viewer, "#!/bin/sh\n")
	c["centurion-explorer"]["bin/centurion-explorer"] = viewer
	// As planar does: its explorer command becomes the page PLANAR_EXPLORER names,
	// else the installed default.
	c["planar"]["bin/planar"] = "#!/bin/sh\ncase \"${1:-}\" in --version) echo planar; exit ;; explorer) shift; exec \"${PLANAR_EXPLORER:-$PLANAR_INSTALLED_EXPLORER}\" \"$@\" ;; esac\n"
	c["planar-explorer"]["bin/planar-explorer"] = viewer
	m.publish("1", c)
	expect(t, m.bootstrap("--from-dir", m.release), 0)
	expect(t, m.lgs("check"), 0)
	expect(t, m.lgs("ps"), 0, "No services are running")
	// Only a viewer gets a socket.
	expect(t, m.lgs("forma", "check"), 0, "CTRN_CONTROL=\n")

	start := func(args ...string) (int, func() int) {
		cmd := m.command(filepath.Join(m.legatus, "bin", "lgs"), args...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len("ready\n"))
		if _, err := out.Read(buf); err != nil {
			t.Fatal(err)
		}
		done := false
		t.Cleanup(func() {
			if !done {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return cmd.Process.Pid, func() int {
			done = true
			_ = cmd.Wait()
			return cmd.ProcessState.ExitCode()
		}
	}
	formaPID, formaDone := start("forma", "serve")
	explorer := m.command(filepath.Join(m.legatus, "bin", "centurion-explorer"))
	out, err := explorer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := explorer.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Read(make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if explorer.ProcessState == nil {
			_ = explorer.Process.Kill()
			_ = explorer.Wait()
		}
	})

	pagePID, pageDone := start("planar", "explorer", "--no-open")
	expect(t, m.lgs("ps"), 0, "Forma viewer", strconv.Itoa(formaPID), "Centurion Explorer", strconv.Itoa(explorer.Process.Pid),
		"Planar Explorer", strconv.Itoa(pagePID))
	expect(t, m.lgs("stop", "planar"), 0, "Stopped Planar Explorer")
	if pageDone() != 0 {
		t.Fatal("Planar Explorer")
	}
	if r := m.lgs("ps"); strings.Contains(r.out, "Planar Explorer") || !strings.Contains(r.out, "Forma viewer") || !strings.Contains(r.out, "Centurion Explorer") {
		t.Fatalf("%+v", r)
	}
	expect(t, m.lgs("stop", "forma"), 0, "Stopped Forma viewer")
	if formaDone() != 0 {
		t.Fatal("forma viewer")
	}
	expect(t, m.lgs("stop"), 0, "Stopped Centurion Explorer")
	if err := explorer.Wait(); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("stop"), 0, "No matching services")
	expect(t, m.lgs("stop", "planar"), 0, "No matching services")
	expect(t, m.lgs("stop", "other"), 2, "not a tool")
}
