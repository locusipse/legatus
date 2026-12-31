package service

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/faketools"
	"github.com/locusipse/legatus/internal/testenv"
)

func TestMain(m *testing.M) {
	fake.Main()
	testenv.Clear()
	settleWait = 300 * time.Millisecond
	os.Exit(m.Run())
}

// short is a folder whose sockets fit in a unix socket path.
func short(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "lg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

type fixture struct {
	set  Set
	root string
	db   string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := short(t)
	f := fixture{root: root, set: Set{Centurion: filepath.Join(root, "c"), CLI: filepath.Join(root, "centurion"), Viewers: filepath.Join(root, "run")}}
	f.db = filepath.Join(f.set.Centurion, "data", "centurion.db")
	for _, d := range []string{filepath.Dir(f.db), f.set.Viewers} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, f.set.CLI, fake.Script("cli"), 0o755)
	return f
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) state(t *testing.T, s fake.State) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.set.Centurion, "fake.json"), string(data), 0o600)
}

// viewer starts a fake viewer whose socket is named for its process ID, as a
// launcher names it.
func (f fixture) viewer(t *testing.T, prefix string) *exec.Cmd {
	t.Helper()
	first := filepath.Join(f.set.Viewers, "new.sock")
	cmd := fake.Start(t, "viewer", []string{"CTRN_CONTROL=" + first})
	named := filepath.Join(f.set.Viewers, prefix+strconv.Itoa(cmd.Process.Pid)+".sock")
	if err := os.Rename(first, named); err != nil {
		t.Fatal(err)
	}
	return cmd
}

// other starts a process that is no service, to stand for a program that got
// the process ID an old record names.
func other(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func alive(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	// A killed child stays until it is waited for, so ask the system whether
	// it has exited.
	var status syscall.WaitStatus
	pid, err := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil)
	if pid != 0 || err != nil {
		t.Fatalf("process %d was ended: %v %v", cmd.Process.Pid, status, err)
	}
}

func stop(t *testing.T, set Set, tool string) (stopped []string, err error) {
	t.Helper()
	err = set.Stop(context.Background(), tool, func(s Service) { stopped = append(stopped, s.Name) })
	return stopped, err
}

func names(t *testing.T, set Set) string {
	t.Helper()
	list, err := set.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range list {
		out = append(out, s.Name+"="+s.State)
	}
	return strings.Join(out, "; ")
}

func TestListAndStopEverything(t *testing.T) {
	f := newFixture(t)
	explorer, forma := f.viewer(t, ExplorerPrefix), f.viewer(t, FormaPrefix)
	daemon := fake.Start(t, "daemon", nil, f.db)
	got := names(t, f.set)
	for _, want := range []string{"Centurion Explorer=idle", "Forma viewer=idle", "centuriond=on_demand, idle"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %q in %s", want, got)
		}
	}

	stopped, err := stop(t, f.set, "forma")
	if err != nil || strings.Join(stopped, ",") != "Forma viewer" || !fake.Ended(forma) {
		t.Fatal(stopped, err)
	}
	alive(t, explorer)

	stopped, err = stop(t, f.set, "")
	if err != nil || strings.Join(stopped, ",") != "Centurion Explorer,centuriond" {
		t.Fatal(stopped, err)
	}
	if !fake.Ended(explorer) || !fake.Ended(daemon) {
		t.Fatal("still running")
	}
	if got := names(t, f.set); got != "" {
		t.Fatal(got)
	}
}

func TestAPageIsListedWithItsAddressAndStoppedAlone(t *testing.T) {
	f := newFixture(t)
	explorer := f.viewer(t, ExplorerPrefix)
	for _, tc := range []struct{ said, shown string }{
		{"http://127.0.0.1:7460/", ", http://127.0.0.1:7460/"},
		{"http://elsewhere.example/", ""},
	} {
		t.Setenv("FAKE_VIEWER_URL", tc.said)
		planar := f.viewer(t, PlanarPrefix)
		got := names(t, f.set)
		if !strings.Contains(got, "Planar Explorer=idle, exits in 1s"+tc.shown+"; ") && !strings.HasSuffix(got, "Planar Explorer=idle, exits in 1s"+tc.shown) {
			t.Fatal(got)
		}
		stopped, err := stop(t, f.set, "planar")
		if err != nil || strings.Join(stopped, ",") != "Planar Explorer" || !fake.Ended(planar) {
			t.Fatal(stopped, err)
		}
		alive(t, explorer)
	}
}

func TestABusyDaemonIsLeftAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		state fake.State
		err   string
	}{
		"unfinished runs":   {fake.State{Runs: []string{"r1"}}, "1 unfinished run(s), including r1"},
		"held":              {fake.State{Reason: "held", Holds: []string{"h"}}, "held by 1 client"},
		"working":           {fake.State{Reason: "active_work"}, "busy (active_work)"},
		"a timer":           {fake.State{Reason: "armed_timer"}, "busy (armed_timer)"},
		"started by hand":   {fake.State{Mode: "long_running", Reason: "long_running"}, "started by hand"},
		"does not answer":   {fake.State{StatusFails: true}, "does not answer"},
		"ignores the stop":  {fake.State{IgnoreStop: true}, "still served"},
		"busy with a reply": {fake.State{Reason: "request_in_flight"}, "busy (request_in_flight)"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.state(t, tc.state)
			daemon := fake.Start(t, "daemon", nil, f.db)
			stopped, err := stop(t, f.set, "")
			if err == nil || !strings.Contains(err.Error(), tc.err) || len(stopped) != 0 {
				t.Fatal(stopped, err)
			}
			alive(t, daemon)
		})
	}
}

// A centurion of another version than the daemon cannot read the database
// beside it, so the daemon is asked. It is stopped only when it says that no
// run is unfinished.
func TestADaemonOfAnotherVersionIsAskedForItsRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		runs []Run
		err  error
		says string
	}{
		"none unfinished": {runs: []Run{}},
		"one unfinished":  {runs: []Run{{ID: "r1", Status: "pending"}}, says: "1 unfinished run(s), including r1 (pending)"},
		"does not say":    {err: errors.New("no run.list"), says: "a daemon is serving"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.state(t, fake.State{ListRefused: true})
			var asked string
			f.set.Ask = func(_ context.Context, database string) ([]Run, error) {
				asked = database
				return tc.runs, tc.err
			}
			daemon := fake.Start(t, "daemon", nil, f.db)
			stopped, err := stop(t, f.set, "")
			if asked != f.db {
				t.Error("asked of", asked)
			}
			if tc.says == "" {
				if err != nil || len(stopped) != 1 || !fake.Ended(daemon) {
					t.Fatal(stopped, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.says) || len(stopped) != 0 {
				t.Fatal(stopped, err)
			}
			alive(t, daemon)
		})
	}
}

func TestADaemonWithoutAProgramToAsk(t *testing.T) {
	f := newFixture(t)
	f.set.CLI = ""
	daemon := fake.Start(t, "daemon", nil, f.db)
	if _, err := stop(t, f.set, ""); err == nil || !strings.Contains(err.Error(), "no centurion program") {
		t.Fatal(err)
	}
	alive(t, daemon)
}

func TestARunWithoutADaemonIsReported(t *testing.T) {
	f := newFixture(t)
	lock, err := os.Create(f.db + ".centuriond.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := stop(t, f.set, "centurion"); err == nil || !strings.Contains(err.Error(), "wait for it to end") {
		t.Fatal(err)
	}
}

func TestStaleRecordsAndReusedProcessIDs(t *testing.T) {
	f := newFixture(t)
	p := other(t)
	pid := strconv.Itoa(p.Process.Pid)
	// A lock file nobody holds, naming a live process.
	write(t, f.db+".serve.lock", pid, 0o600)
	write(t, f.db+".centuriond.lock", "pid "+pid+" (centuriond)\n", 0o600)
	// A socket left behind, named for a process ID now another program's.
	sock := filepath.Join(f.set.Viewers, "e"+pid+".sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	// A record of ctrn naming it, with nothing on the port.
	sessions := filepath.Join(f.root, "s")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sessions, strconv.Itoa(freePort(t))+".json"), `{"Name":"Centurion","PID":`+pid+`}`, 0o600)
	write(t, filepath.Join(sessions, strconv.Itoa(freePort(t))+".json"), `not json`, 0o600)
	f.set.Sessions = []string{sessions}

	if got := names(t, f.set); got != "" {
		t.Fatal(got)
	}
	if stopped, err := stop(t, f.set, ""); err != nil || len(stopped) != 0 {
		t.Fatal(stopped, err)
	}
	alive(t, p)
	if _, err := os.Lstat(sock); err != nil {
		t.Fatal("removed a socket whose process ID is in use")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestAnUnverifiedServerIsNotTouched(t *testing.T) {
	f := newFixture(t)
	p := other(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	sessions := filepath.Join(f.root, "s")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	write(t, filepath.Join(sessions, port+".json"), `{"Name":"Forma","PID":`+strconv.Itoa(p.Process.Pid)+`}`, 0o600)
	f.set.Sessions = []string{sessions}
	if _, err := stop(t, f.set, ""); err == nil || !strings.Contains(err.Error(), "something listens on port "+port) {
		t.Fatal(err)
	}
	alive(t, p)

	// A control socket answering for another process is not the viewer.
	v := f.viewer(t, ExplorerPrefix)
	wrong := filepath.Join(f.set.Viewers, "e"+strconv.Itoa(p.Process.Pid)+".sock")
	if err := os.Rename(filepath.Join(f.set.Viewers, "e"+strconv.Itoa(v.Process.Pid)+".sock"), wrong); err != nil {
		t.Fatal(err)
	}
	f.set.Sessions = nil
	if _, err := stop(t, f.set, ""); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatal(err)
	}
	alive(t, v)
	alive(t, p)
}

func TestDatabase(t *testing.T) {
	home := t.TempDir()
	for config, want := range map[string]string{
		"":                                "data/centurion.db",
		"[daemon]\ndatabase = \"x/y.db\"": "x/y.db",
		"[daemon] # c\n database='/abs/z.db' # c":   "/abs/z.db",
		"[other]\ndatabase = \"no.db\"\n[daemon]\n": "data/centurion.db",
	} {
		write(t, filepath.Join(home, "config.toml"), config, 0o600)
		got, err := Database(home)
		if !filepath.IsAbs(want) {
			want = filepath.Join(home, want)
		}
		if err != nil || got != want {
			t.Errorf("%q: %s %v", config, got, err)
		}
	}
}

// A viewer ctrn recorded is stopped over its control socket, also where the
// usual socket path is too long and ctrn used the short one.
func TestAViewerRecordedByCtrn(t *testing.T) {
	for name, long := range map[string]bool{"control": false, "short path": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			sessions := filepath.Join(f.root, "s")
			port := strconv.Itoa(freePort(t))
			socket := filepath.Join(sessions, "control", port+".sock")
			if long {
				// control/<port>.sock passes 103 bytes, c/<port> does not.
				sessions = filepath.Join(f.root, strings.Repeat("s", socketMax-len(f.root)-len("//c/")-len(port)))
				socket = filepath.Join(sessions, "c", port)
			}
			if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
				t.Fatal(err)
			}
			v := fake.Start(t, "viewer", []string{"CTRN_CONTROL=" + socket})
			write(t, filepath.Join(sessions, port+".json"), `{"Name":"Forma","PID":`+strconv.Itoa(v.Process.Pid)+`}`, 0o600)
			f.set.Sessions = []string{sessions}
			stopped, err := stop(t, f.set, "")
			if err != nil || strings.Join(stopped, ",") != "Forma viewer" || !fake.Ended(v) {
				t.Fatal(stopped, err)
			}
		})
	}
}

func TestSocketsFit(t *testing.T) {
	if !SocketsFit("/h/run") || SocketsFit("/"+strings.Repeat("h", socketMax)) {
		t.Fatal("wrong")
	}
}

func TestStopWaitsForADaemonThatHasJustEndedWork(t *testing.T) {
	f := newFixture(t)
	f.state(t, fake.State{Reason: "active_work"})
	daemon := fake.Start(t, "daemon", nil, f.db)
	// The daemon says it works for a moment after its last work has ended.
	idle := filepath.Join(f.root, "idle.json")
	write(t, idle, "{}", 0o600)
	later := time.AfterFunc(settleWait/3, func() { _ = os.Rename(idle, filepath.Join(f.set.Centurion, "fake.json")) })
	defer later.Stop()
	stopped, err := stop(t, f.set, "")
	if err != nil || strings.Join(stopped, ",") != "centuriond" || !fake.Ended(daemon) {
		t.Fatal(stopped, err)
	}
}

// An install with lgs says how a run is answered first, and that a run goes on
// under the next daemon.
func TestAnUnfinishedRunSaysHowToAnswerIt(t *testing.T) {
	f := newFixture(t)
	f.state(t, fake.State{Runs: []string{"r1"}})
	daemon := fake.Start(t, "daemon", nil, f.db)
	f.set.Follow = true
	_, err := stop(t, f.set, "")
	if err == nil {
		t.Fatal("stopped")
	}
	for _, want := range []string{"'lgs follow r1'", "'lgs follow --stop r1'", "'lgs centurion serve stop'", "goes on under the next daemon", "lost and still paid"} {
		if !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
	}
	if strings.Contains(err.Error(), "to stop it anyway: \"") {
		t.Error(err)
	}
	alive(t, daemon)
}

// Every advice to stop a daemon that may be at work says what that costs, and
// names a command an lgs user can type.
func TestTheAdviceToStopSaysWhatItCosts(t *testing.T) {
	f := newFixture(t)
	f.state(t, fake.State{Reason: "active_work"})
	daemon := fake.Start(t, "daemon", nil, f.db)
	f.set.Follow = true
	_, stopped := stop(t, f.set, "")
	_, _, quiet := f.set.Quiet(context.Background(), f.db)
	for _, err := range []error{stopped, quiet} {
		if err == nil {
			t.Fatal("stopped")
		}
		for _, want := range []string{"lgs centurion serve stop", "a model turn under way is lost and still paid", "waiting for the run to end is the safe way"} {
			if !strings.Contains(err.Error(), want) {
				t.Error(want, "is not said:", err)
			}
		}
		if strings.Contains(err.Error(), "CENTURION_HOME=") {
			t.Error(err)
		}
	}
	alive(t, daemon)
}
