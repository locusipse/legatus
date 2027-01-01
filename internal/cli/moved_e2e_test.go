//go:build darwin || linux

package cli

// A setup that is moved, with a real Centurion that can join a moved store
// (LGS_E2E_CENTURION_REJOIN, a folder with centurion and centuriond) and an
// earlier one that wrote it (LGS_E2E_CENTURION_040, beside its centuriond).

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

type movedWorld struct {
	t               *testing.T
	root, old, home string
	was, next       string // the folders of the two Centurions
	self, platform  string
	program         []byte
}

// newMoved is a user with an old install under ~/.centurion, whose runs have
// all ended, made by the earlier Centurion.
func newMoved(t *testing.T) *movedWorld {
	t.Helper()
	next, earlier := os.Getenv("LGS_E2E_CENTURION_REJOIN"), os.Getenv("LGS_E2E_CENTURION_040")
	if next == "" || earlier == "" {
		t.Skip("set LGS_E2E_CENTURION_REJOIN and LGS_E2E_CENTURION_040")
	}
	// A socket path is short.
	root, err := os.MkdirTemp("/tmp", "lgm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, v := range []string{"LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "CENTURION_DATABASE", "CENTURION_STORE"} {
		t.Setenv(v, "")
	}
	w := &movedWorld{t: t, root: root, old: filepath.Join(root, ".centurion"), home: filepath.Join(root, ".legatus"), was: filepath.Dir(earlier), next: next}
	if w.self, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	if w.program, err = os.ReadFile(w.self); err != nil {
		t.Fatal(err)
	}
	if w.platform, err = hostPlatform(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"centurion", "centuriond"} {
		w.write(filepath.Join(w.old, "bin", name), "#!/bin/sh\nexec '"+filepath.Join(w.was, name)+"' \"$@\"\n")
	}
	w.write(filepath.Join(w.old, "config.toml"), "[daemon]\ndatabase = \"data/centurion.db\"\n")
	if err := os.MkdirAll(filepath.Join(w.old, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.stop)
	const manifest = `"version":1,"entry":"main.lua","lua_version":"5.5","engine_version":"lua-5.5-v11",` +
		`"input_contract":{"schema_version":1,"additional_properties":true,"required":{}},"authorized_principals":["local","alice"],`
	// wait stays at a gate until it is answered.
	for name, b := range map[string][2]string{
		"wait": {`"grants":[{"capability":"store.put","limits":{"records":["gate","gate_settlement"]}},` +
			`{"capability":"store.read","limits":{"records":["gate_answer","steering_note"]}}]}`,
			"local wf = require(\"centurion.workflow\")\nif not wf.gate(\"go\", \"ok?\") then return wf.fail(\"rejected\", \"r\") end\nreturn wf.finish({done=true})\n"},
		"done": {`"grants":[]}`, "return workflow.complete(\"{}\")\n"},
	} {
		w.write(filepath.Join(w.root, name, "bundle.json"), `{"schema_version":1,"name":"`+name+`",`+manifest+b[0])
		w.write(filepath.Join(w.root, name, "main.lua"), b[1])
	}
	for _, db := range []string{"", "second.db"} {
		w.must(w.inOld(db, "--daemon", "never", "bundle", "install", filepath.Join(w.root, "wait")))
		w.must(w.inOld(db, "--daemon", "never", "bundle", "install", filepath.Join(w.root, "done")))
		w.must(w.inOld(db, "run", "start", "done", "--wait"))
		w.must(w.inOld("", serveStop(w.old, db)...))
	}
	return w
}

func (w *movedWorld) write(path, content string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		w.t.Fatal(err)
	}
}

// inOld is the old centurion on a database of the old install.
func (w *movedWorld) inOld(db string, args ...string) *exec.Cmd {
	if db != "" {
		args = append([]string{"--database", filepath.Join(w.old, "data", db)}, args...)
	}
	cmd := exec.Command(filepath.Join(w.old, "bin", "centurion"), args...)
	cmd.Env = append(os.Environ(), "CENTURION_HOME="+w.old)
	return cmd
}

func (w *movedWorld) must(cmd *exec.Cmd) string {
	w.t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatal(cmd.Args, err, string(out))
	}
	return string(out)
}

// serveStop stops the daemon of a database of the home.
func serveStop(home, db string) []string {
	if db == "" {
		db = "centurion.db"
	}
	return []string{"serve", "stop", "--database", filepath.Join(home, "data", db)}
}

// release is one whose Centurion is that of the folder, with env for its
// script to read.
func (w *movedWorld) release(rel, centurion, script string) string {
	comps := fake.WithWorkflows(fake.Standard(rel), "legatus")
	comps["centurion"]["bin/centurion"] = "#!/bin/sh\n" + script + "exec '" + filepath.Join(centurion, "centurion") + "' \"$@\"\n"
	comps["centurion"]["bin/centuriond"] = "#!/bin/sh\nexec '" + filepath.Join(centurion, "centuriond") + "' \"$@\"\n"
	for name := range comps["legatus"] {
		if strings.HasPrefix(name, "share/legatus/workflows/") {
			delete(comps["legatus"], name)
		}
	}
	for _, name := range []string{"workflows.json", "paint/bundle.json", "paint/main.lua"} {
		data, err := os.ReadFile(filepath.Join("..", "run", "testdata", "workflows", name))
		if err != nil {
			w.t.Fatal(err)
		}
		comps["legatus"]["share/legatus/workflows/"+name] = string(data)
	}
	return fake.Write(w.t, w.t.TempDir(), rel, w.platform, comps, w.program)
}

// lgs runs lgs as a process of its own.
func (w *movedWorld) lgs(env []string, args ...string) (string, error) {
	cmd := exec.Command(w.self, args...)
	cmd.Env = append(append(os.Environ(), commandEnv+"=1", "LGS_GO_ON=1", noSelfUpdate+"=1"), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// move copies the old install into a new one of the release.
func (w *movedWorld) move(release string) string {
	w.t.Helper()
	out, err := w.lgs(nil, "install", "--from-dir", release, "--copy-from-centurion")
	if err != nil {
		w.t.Fatal(err, out)
	}
	return out
}

// runs starts a run in the moved home's database and waits for its end, which
// takes a daemon that starts.
func (w *movedWorld) runs(db string) {
	w.t.Helper()
	script := filepath.Join(w.root, "done.lua")
	w.write(script, "return workflow.complete([[{\"ok\":true}]])\n")
	args := []string{"script", "run", "--wait", script}
	if db != "" {
		args = append([]string{"--database", filepath.Join(w.home, "centurion", "data", db)}, args...)
	}
	cmd := exec.Command(filepath.Join(w.home, "bin", "centurion"), args...)
	if out := w.must(cmd); !strings.Contains(out, "completed") {
		w.t.Fatal(out)
	}
}

// backByHand pastes what was printed to go back by hand. The release source of
// the test holds one release, so going back is done with that of before.
func (w *movedWorld) backByHand(said, before string) {
	w.t.Helper()
	_, pasted, found := strings.Cut(said, "To go back to release 0.4.0 all the same")
	if !found {
		w.t.Fatal("no way by hand in:\n", said)
	}
	_, pasted, _ = strings.Cut(pasted, "\n\n    ")
	pasted, _, _ = strings.Cut(pasted, "\n\n")
	lines := strings.Split(pasted, " && \\\n    ")
	var aside, restore []string
	for _, l := range lines {
		l, _, _ = strings.Cut(strings.TrimSpace(l), "\nlgs:")
		switch {
		case strings.Contains(l, " update --release "):
		case strings.Contains(l, " db restore "):
			restore = append(restore, l)
		default:
			aside = append(aside, l)
		}
	}
	shell := func(lines []string) {
		w.must(exec.Command("/bin/sh", "-c", strings.Join(lines, " && ")))
	}
	shell(aside)
	if said, err := w.lgs(nil, "install", "--from-dir", before); err != nil {
		w.t.Fatal(err, said)
	}
	shell(restore)
	// The runs of the backup are listed again by the older Centurion.
	out := w.must(exec.Command(filepath.Join(w.home, "bin", "centurion"), "--daemon", "never", "run", "list"))
	if !strings.Contains(out, "pending") && !strings.Contains(out, "waiting") {
		w.t.Fatal(out)
	}
}

// follow runs the commands said, as a person who pastes them would.
func (w *movedWorld) follow(said, pattern string) {
	w.t.Helper()
	found := regexp.MustCompile(pattern).FindAllStringSubmatch(said, -1)
	if found == nil {
		w.t.Fatal("no command in:\n", said)
	}
	for _, m := range found {
		cmd := exec.Command("/bin/sh", "-c", m[1])
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(w.home, "bin")+":/usr/bin:/bin")
		w.must(cmd)
	}
}

// stop ends the daemons the test's commands started, each by its own command.
func (w *movedWorld) stop() {
	if w.t.Failed() {
		for _, home := range []string{w.old, filepath.Join(w.home, "centurion")} {
			if log, err := os.ReadFile(filepath.Join(home, "data", "centurion.db.serve.log")); err == nil {
				w.t.Log(home, string(log[max(0, len(log)-1500):]))
			}
		}
	}
	for _, dir := range []string{w.old, filepath.Join(w.home, "centurion")} {
		program := filepath.Join(w.home, "bin", "centurion")
		if dir == w.old {
			program = filepath.Join(w.old, "bin", "centurion")
		}
		for _, db := range []string{"centurion.db", "second.db"} {
			cmd := exec.Command(program, "serve", "stop", "--database", filepath.Join(dir, "data", db))
			cmd.Env = append(os.Environ(), "CENTURION_HOME="+dir)
			_ = cmd.Run()
		}
	}
}

func TestARealMoveIsRefusedUntilEveryRunHasEnded(t *testing.T) {
	w := newMoved(t)
	w.must(w.inOld("", "--principal", "alice", "run", "start", "wait", "--local"))
	w.must(w.inOld("second.db", "run", "start", "wait", "--local"))
	time.Sleep(time.Second)
	w.must(w.inOld("", serveStop(w.old, "")...))
	w.must(w.inOld("", serveStop(w.old, "second.db")...))
	release := w.release("1", w.next, "")

	said, err := w.lgs(nil, "install", "--from-dir", release, "--copy-from-centurion")
	if err == nil || !strings.Contains(said, "2 unfinished run(s)") || !strings.Contains(said, "--principal alice") {
		t.Fatal(err, said)
	}
	w.follow(said, `or cancel it: +(.+)`)
	// The commands leave a daemon on the second database, which lgs names.
	said, err = w.lgs(nil, "install", "--from-dir", release, "--copy-from-centurion")
	if err != nil {
		w.follow(said, `stop its daemon with '(.+)' and`)
		w.move(release)
	}
	w.runs("")
	w.runs("second.db")
}

func TestARealMoveWithoutTheOldCenturion(t *testing.T) {
	w := newMoved(t)
	if err := os.RemoveAll(filepath.Join(w.old, "bin")); err != nil {
		t.Fatal(err)
	}
	said := w.move(w.release("1", w.next, ""))
	// The second database is joined and no more: what is printed brings it up
	// to date, and then its runs are listed.
	w.follow(said, `To do that: (.+)`)
	w.must(exec.Command(filepath.Join(w.home, "bin", "centurion"), "--database",
		filepath.Join(w.home, "centurion", "data", "second.db"), "--daemon", "never", "run", "list"))
	w.runs("")
	w.runs("second.db")
}

// The releases are named as their Centurions are, which is what Centurion
// records and lgs compares.
//
// A setup moved by a release whose Centurion could not join the store.
func TestARealUpdateMendsASetupMovedBefore(t *testing.T) {
	for name, open := range map[string]bool{"every run ended": false, "a run open in both": true} {
		t.Run(name, func(t *testing.T) {
			w := newMoved(t)
			before := w.release("0.4.0", w.was, "")
			if said, err := w.lgs(nil, "install", "--from-dir", before, "--copy-from-centurion"); err != nil {
				t.Fatal(err, said)
			}
			// The earlier release did not look at runs: one that waited was
			// copied. The old install's files are put in place as it left them.
			if open {
				w.must(w.inOld("", "--daemon", "never", "run", "start", "wait", "--local"))
				files, err := filepath.Glob(filepath.Join(w.old, "data", "centurion*.db*"))
				if err != nil {
					t.Fatal(err)
				}
				for _, file := range files {
					data, err := os.ReadFile(file)
					if err != nil {
						t.Fatal(err)
					}
					if !strings.HasSuffix(file, ".lock") {
						w.write(filepath.Join(w.home, "centurion", "data", filepath.Base(file)), string(data))
					}
				}
			}
			after := w.release("0.5.0", w.next, "")
			said, err := w.lgs(nil, "install", "--from-dir", after)
			if err != nil {
				t.Fatal(err, said)
			}
			byHand := said
			if open {
				// Said before the database is backed up, and one step in the
				// new home settles it.
				if warned := strings.Index(said, "lgs will not go back to release 0.4.0"); warned < 0 ||
					warned > strings.Index(said, "backed up") {
					t.Fatal(said)
				}
				// What is printed for the old home runs there.
				w.follow(said, `(?m)^ +(env CENTURION_HOME=.+ (?:run list|gate list \S+))$`)
				w.must(w.inOld("", serveStop(w.old, "")...))
				w.follow(said, `(?m)^ +(\S+/bin/centurion --database .+ --daemon never run cancel \S+)$`)
				if said, err = w.lgs(nil, "install", "--from-dir", after); err != nil {
					t.Fatal(err, said)
				}
			}
			if !strings.Contains(said, "joined Centurion's store") {
				t.Fatal(said)
			}
			w.runs("")
			// The old home was not brought up to date: its own program reads it.
			w.must(w.inOld("", "--daemon", "never", "run", "list"))
			said, err = w.lgs(nil, "install", "--from-dir", before)
			if open {
				if err == nil || !strings.Contains(said, "no backup that it can use") {
					t.Fatal(err, said)
				}
				w.backByHand(byHand, before)
				return
			}
			if err != nil {
				t.Fatal(err, said)
			}
			w.runs("")
		})
	}
}

// A move cut off between placing the copy and joining its stores is finished
// by the next try.
func TestARealMoveCutBeforeTheStoresAreJoined(t *testing.T) {
	w := newMoved(t)
	release := w.release("0.5.0", w.next, `case "$*" in *--check*) ;; *"db rejoin") [ -z "${CUT:-}" ] || { kill -KILL $PPID; exit 1; } ;; esac`+"\n")
	said, err := w.lgs([]string{"CUT=1"}, "install", "--from-dir", release, "--copy-from-centurion")
	var status syscall.WaitStatus
	if exit, ok := err.(*exec.ExitError); ok {
		status, _ = exit.Sys().(syscall.WaitStatus)
	}
	if !status.Signaled() {
		t.Fatal("not cut:", err, said)
	}
	if said, err = w.lgs(nil, "install", "--from-dir", release); err != nil {
		t.Fatal(err, said)
	}
	w.runs("")
	w.runs("second.db")
	// The backup was made with the store joined, so going back works.
	if said, err = w.lgs(nil, "install", "--from-dir", w.release("0.4.0", w.was, "")); err != nil {
		t.Fatal(err, said)
	}
	w.runs("")
}

// A store the environment names is not in the folder that is copied.
func TestARealMoveWithAStoreElsewhere(t *testing.T) {
	w := newMoved(t)
	data := filepath.Join(w.old, "data")
	beside := filepath.Join(data, "centurion-store.db")
	elsewhere := filepath.Join(w.root, "elsewhere", "kept.db")
	if err := os.MkdirAll(filepath.Dir(elsewhere), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, end := range []string{"", "-wal", "-shm"} {
		if err := os.Rename(beside+end, elsewhere+end); err != nil && end == "" {
			t.Fatal(err)
		}
	}
	release := w.release("1", w.next, "")
	said, err := w.lgs([]string{"CENTURION_STORE=" + elsewhere}, "install", "--from-dir", release, "--copy-from-centurion")
	if err == nil || !strings.Contains(said, "unset CENTURION_STORE") || !strings.Contains(said, beside) {
		t.Fatal(err, said)
	}
	// As the message says.
	for _, end := range []string{"", "-wal"} {
		if content, err := os.ReadFile(elsewhere + end); err == nil {
			w.write(beside+end, string(content))
		}
	}
	w.move(release)
	w.runs("")
}
