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
	"github.com/locusipse/legatus/internal/faketerm"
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

// A waiting run of another principal: what is printed for it works as printed.
func TestARealMoveWithAnotherPrincipalsRun(t *testing.T) {
	w := newMoved(t)
	// The old daemon takes the run up to its gate.
	w.must(w.inOld("", "--principal", "alice", "run", "start", "wait"))
	time.Sleep(time.Second)
	w.must(w.inOld("", serveStop(w.old, "")...))
	release := w.release("1", w.next, "")

	said, err := w.lgs(nil, "install", "--from-dir", release, "--copy-from-centurion")
	if err == nil || !strings.Contains(said, "cannot tell whether it maps alice to one") || strings.Contains(said, "gate approve") {
		t.Fatal(err, said)
	}
	w.follow(said, `see what it asks: +(.+)`)
	w.follow(said, `if it is no gate: +(.+)`)
	w.follow(said, `or cancel it: +(.+)`)
	said, err = w.lgs(nil, "install", "--from-dir", release, "--copy-from-centurion")
	if err != nil {
		w.follow(said, `stop its daemon with '(.+)' and`)
		w.move(release)
	}
	w.runs("")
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
				// The backup from before the join is not offered.
				if !strings.Contains(byHand, "lgs cannot go back to release 0.4.0") || strings.Contains(byHand, "db restore") {
					t.Fatal(byHand)
				}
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

// A home moved by the published lgs, whose waiting run was then finished in
// the old home, which is gone: the run does not act again without a yes.
func TestARealUpdateAsksBeforeItKeepsRunsItCannotCompare(t *testing.T) {
	published := os.Getenv("LGS_E2E_PUBLISHED")
	if published == "" {
		t.Skip("set LGS_E2E_PUBLISHED to the lgs of release 2027.1.1")
	}
	old, err := os.ReadFile(published)
	if err != nil {
		t.Fatal(err)
	}
	// The old folder gone, or another database of Centurion at its path.
	for _, c := range []struct{ name, answer string }{{"y", "y"}, {"n", "n"}, {"another database", "n"}} {
		answer := c.answer
		t.Run(c.name, func(t *testing.T) {
			w := newMoved(t)
			w.must(w.inOld("", "run", "start", "wait"))
			time.Sleep(time.Second)
			w.must(w.inOld("", serveStop(w.old, "")...))
			self := w.program
			w.program = old
			before := w.release("0.4.0", w.was, "")
			w.program = self
			move := exec.Command(published, "install", "--from-dir", before, "--copy-from-centurion")
			move.Env = append(os.Environ(), "LGS_GO_ON=1")
			w.must(move)
			listed := w.must(w.inOld("", "--daemon", "never", "run", "list"))
			var id string
			for _, l := range strings.Split(listed, "\n") {
				if strings.Contains(l, "waiting_user") {
					id = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`).FindString(l)
				}
			}
			if id == "" {
				t.Fatal("no run waits in the old home:", listed)
			}
			// Finished there, and the folder removed.
			w.must(w.inOld("", "gate", "approve", id))
			time.Sleep(time.Second)
			w.must(w.inOld("", serveStop(w.old, "")...))
			if c.name != "another database" {
				if err := os.RemoveAll(w.old); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.RemoveAll(filepath.Join(w.old, "data")); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(w.old, "data"), 0o700); err != nil {
					t.Fatal(err)
				}
				w.must(w.inOld("", "--daemon", "never", "run", "list"))
			}
			after := w.release("0.5.0", w.next, "")
			approve := func() (string, error) {
				out, err := exec.Command(filepath.Join(w.home, "bin", "centurion"), "gate", "approve", id).CombinedOutput()
				return string(out), err
			}

			// With no terminal nothing is joined.
			said, err := w.lgs(nil, "install", "--from-dir", after)
			if err != nil || !strings.Contains(said, "would act again") || strings.Contains(said, "joined Centurion's store to "+
				filepath.Join(w.home, "centurion", "data", "centurion.db")) {
				t.Fatal(err, said)
			}
			if out, err := approve(); err == nil || !strings.Contains(out, "store_mismatch") {
				t.Fatal("not refused:", err, out)
			}
			w.follow(said, `(?m)^ +('.+/bin/centurion' --database .+ run show \S+)$`)
			w.follow(said, `(?m)^ +('.+/bin/centurion' --database .+ gate list \S+)$`)
			if out, err := w.lgs(nil, "check"); err == nil || !strings.Contains(out, "asks whether to keep them") {
				t.Fatal(err, out)
			}

			cmd := exec.Command(w.self, "install", "--from-dir", after)
			cmd.Env = append(os.Environ(), commandEnv+"=1", "LGS_GO_ON=1", noSelfUpdate+"=1", "TERM=xterm")
			term := faketerm.Start(t, cmd)
			term.Wait("[y/N]")
			term.Send(answer + "\r")
			if code := term.Exit(); code != 0 {
				t.Fatal(code, term.Text())
			}
			if answer == "y" {
				if out, err := approve(); err != nil {
					t.Fatal(out, term.Text())
				}
				return
			}
			if out, err := approve(); err == nil {
				t.Fatal("the run acted:", out)
			}
			// Nor does unrelated work in its own process carry the run out.
			script := filepath.Join(w.root, "other.lua")
			w.write(script, "return workflow.complete([[{}]])\n")
			program := filepath.Join(w.home, "bin", "centurion")
			out, err := exec.Command(program, "script", "run", script, "--local", "--wait").CombinedOutput()
			if err == nil || !strings.Contains(string(out), "store_mismatch") {
				t.Fatal("not refused:", err, string(out))
			}
			if listed := w.must(exec.Command(program, "--daemon", "never", "run", "list")); !regexp.MustCompile(
				`(?m)^.*` + id + `.*waiting_user|^.*waiting_user.*` + id).MatchString(listed) {
				t.Fatal("the run acted:", listed)
			}
			// Cancelled, there is nothing left to ask about.
			w.follow(said, `(?m)^ +('.+/bin/centurion' --database .+ run cancel \S+)$`)
			if said, err = w.lgs(nil, "install", "--from-dir", after); err != nil || !strings.Contains(said, "joined Centurion's store") {
				t.Fatal(err, said)
			}
			w.runs("")
		})
	}
}

// A home moved by the published lgs with two databases: the update joins the
// second one too, asks where a run of it is unfinished, and check is not sound
// until it is joined.
func TestARealUpdateJoinsTheSecondDatabaseOfASetupMovedBefore(t *testing.T) {
	published := os.Getenv("LGS_E2E_PUBLISHED")
	if published == "" {
		t.Skip("set LGS_E2E_PUBLISHED to the lgs of release 2027.1.1")
	}
	old, err := os.ReadFile(published)
	if err != nil {
		t.Fatal(err)
	}
	for name, waits := range map[string]bool{"nothing unfinished": false, "a run waits": true} {
		t.Run(name, func(t *testing.T) {
			w := newMoved(t)
			if waits {
				w.must(w.inOld("second.db", "run", "start", "wait"))
				time.Sleep(time.Second)
				w.must(w.inOld("", serveStop(w.old, "second.db")...))
			}
			self := w.program
			w.program = old
			before := w.release("0.4.0", w.was, "")
			w.program = self
			move := exec.Command(published, "install", "--from-dir", before, "--copy-from-centurion")
			move.Env = append(os.Environ(), "LGS_GO_ON=1")
			w.must(move)
			second := filepath.Join(w.home, "centurion", "data", "second.db")
			if err := os.RemoveAll(w.old); err != nil {
				t.Fatal(err)
			}
			// A person's copy of the data, and a folder nobody can read.
			mine := filepath.Join(w.home, "centurion", "data-mine")
			copied := map[string]string{}
			for _, file := range []string{"second.db", "second-store.db"} {
				content, err := os.ReadFile(filepath.Join(w.home, "centurion", "data", file))
				if err != nil {
					t.Fatal(err)
				}
				copied[file] = string(content)
				w.write(filepath.Join(mine, file), string(content))
			}
			closed := filepath.Join(w.home, "centurion", "closed")
			if err := os.Mkdir(closed, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

			after := w.release("0.5.0", w.next, "")
			said, err := w.lgs(nil, "install", "--from-dir", after)
			if err != nil {
				t.Fatal(err, said)
			}
			if waits {
				if !strings.Contains(said, second+" is not joined") {
					t.Fatal(said)
				}
				if out, err := w.lgs(nil, "check"); err == nil || !strings.Contains(out, "not "+second) {
					t.Fatal(err, out)
				}
				cmd := exec.Command(w.self, "install", "--from-dir", after)
				cmd.Env = append(os.Environ(), commandEnv+"=1", "LGS_GO_ON=1", noSelfUpdate+"=1", "TERM=xterm")
				term := faketerm.Start(t, cmd)
				term.Wait("[y/N]")
				term.Send("y\r")
				if code := term.Exit(); code != 0 {
					t.Fatal(code, term.Text())
				}
				said = term.Text()
			}
			if !strings.Contains(said, "joined Centurion's store to "+second) {
				t.Fatal(said)
			}
			if out, err := w.lgs(nil, "check"); err == nil || !strings.Contains(out, closed) {
				t.Fatal("sound with a folder unread:", err, out)
			}
			if err := os.Remove(closed); err != nil {
				t.Fatal(err)
			}
			if out, err := w.lgs(nil, "check"); err != nil {
				t.Fatal(err, out)
			}
			for file, content := range copied {
				if now, err := os.ReadFile(filepath.Join(mine, file)); err != nil || string(now) != content {
					t.Fatal("the copy was written:", file, err)
				}
			}
			// As printed, and then its runs are listed and a new one ends.
			w.follow(strings.ReplaceAll(said, "\r", ""), `(?m)To do that: (.+ db backup && .+ db migrate)\s*$`)
			w.runs("second.db")
		})
	}
}
