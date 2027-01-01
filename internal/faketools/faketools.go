// Package faketools stands in for centuriond, the centurion CLI and a viewer
// in tests. A test binary that calls Main in TestMain can be run as any of
// them. They end only the processes the test started, and only by asking.
package faketools

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// modeEnv says which fake a test binary runs as.
const modeEnv = "LGS_FAKE"

// State is what the fake centurion answers, from <home>/fake.json.
type State struct {
	Mode        string // "" is on_demand
	Reason      string // "" is within_cooldown
	Holds       []string
	Runs        []string // IDs of unfinished runs
	StatusFails bool
	IgnoreStop  bool // serve stop returns and the daemon stays
	ListRefused bool // run list is refused, as beside a daemon of another version
}

// Main runs the fake the environment names and exits, or returns when it
// names none.
func Main() {
	var err error
	switch os.Getenv(modeEnv) {
	case "":
		return
	case "daemon":
		err = daemon(os.Args[1])
	case "cli":
		err = cli(os.Args[1:])
	case "viewer":
		err = Viewer(os.Getenv("CTRN_CONTROL"))
	default:
		err = errors.New("unknown fake")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Script is a shell program that runs the test binary as the fake named.
func Script(mode string) string {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return "#!/bin/sh\n" + modeEnv + "=" + mode + " exec '" + self + "' \"$@\"\n"
}

// Start runs the test binary as a fake, waits for it to say it is ready, and
// ends it, by its own handle, when the test does.
func Start(t testing.TB, mode string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(append(os.Environ(), env...), modeEnv+"="+mode)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			_ = cmd.Process.Kill()
			<-done
		}
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	go func() { _ = cmd.Wait(); close(done) }()
	if line != "ready\n" {
		t.Fatalf("fake %s said %q: %v", mode, line, err)
	}
	return cmd
}

// Ended waits up to five seconds for the process to end. A child that has
// exited is reaped by Start.
func Ended(cmd *exec.Cmd) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if errors.Is(cmd.Process.Signal(syscall.Signal(0)), os.ErrProcessDone) {
			return true
		}
	}
	return false
}

// markedRuns are the runs a test wrote into db, as "fake-run:<id>:<status>;".
func markedRuns(db string) ([]map[string]string, error) {
	var runs []map[string]string
	for _, p := range []string{db, db + "-wal"} {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, m := range marked.FindAllStringSubmatch(string(data), -1) {
			if !slices.ContainsFunc(runs, func(r map[string]string) bool { return r["id"] == m[1] }) {
				runs = append(runs, map[string]string{"id": m[1], "status": m[2]})
			}
		}
	}
	f, err := os.OpenFile(db, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString("asked")
	return runs, errors.Join(err, f.Close())
}

var marked = regexp.MustCompile(`fake-run:([a-z0-9-]+):([a-z_]+);`)

func hold(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	return f, f.Truncate(0)
}

// daemon holds the locks of db, as centuriond does, until <db>.stop appears.
func daemon(db string) error {
	serve, err := hold(db + ".serve.lock")
	if err != nil {
		return err
	}
	defer serve.Close()
	work, err := hold(db + ".centuriond.lock")
	if err != nil {
		return err
	}
	defer work.Close()
	fmt.Fprint(serve, os.Getpid())
	fmt.Fprintf(work, "pid %d (centuriond)\n", os.Getpid())
	fmt.Println("ready")
	for start := time.Now(); time.Since(start) < 2*time.Minute; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(db + ".stop"); err == nil {
			return errors.Join(os.Remove(db+".stop"), serve.Truncate(0))
		}
	}
	return errors.New("never stopped")
}

func served(db string) int {
	f, err := os.Open(db + ".serve.lock")
	if err != nil {
		return 0
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil {
		return 0
	}
	var pid int
	_, _ = fmt.Fscan(f, &pid)
	return pid
}

// locked reports whether a process holds the lock of path.
func locked(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}

// cli answers the commands lgs runs. It finds the database at
// <home>/data/centurion.db.
func cli(args []string) error {
	home := os.Getenv("CENTURION_HOME")
	db := home + "/data/centurion.db"
	var s State
	if data, err := os.ReadFile(home + "/fake.json"); err == nil {
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// asked is the database a command names; listing its runs writes to it,
	// as centurion writes its tables into whatever it is asked about.
	asked := ""
	if i := slices.Index(args, "--database"); i >= 0 && i+1 < len(args) {
		asked = args[i+1]
		args = slices.Delete(args, i, i+2)
	}
	args = slices.DeleteFunc(args, func(a string) bool { return a == "--daemon" || a == "join" || a == "never" || a == "--json" })
	out := json.NewEncoder(os.Stdout)
	switch strings.Join(args, " ") {
	case "version":
		fmt.Println("centurion fake")
	case "serve status":
		if s.StatusFails {
			return errors.New("unavailable: the daemon does not answer")
		}
		pid := served(db)
		if pid == 0 {
			return out.Encode(map[string]any{"served": false})
		}
		if s.Mode == "" {
			s.Mode = "on_demand"
		}
		if s.Reason == "" {
			s.Reason = "within_cooldown"
		}
		if s.Holds == nil {
			s.Holds = []string{}
		}
		d := map[string]any{"pid": pid, "mode": s.Mode, "reason": s.Reason, "holds": s.Holds}
		if s.Reason == "within_cooldown" {
			d["retires_in_ms"] = 60000
		}
		return out.Encode(map[string]any{"served": true, "daemon": d})
	case "run list":
		if s.ListRefused {
			return fmt.Errorf("a daemon is serving %s; stop it (centurion serve stop --database %s), then run this again", db, db)
		}
		runs := []map[string]string{}
		// State.Runs are those of the configured database.
		if asked == "" || filepath.Base(asked) == "centurion.db" {
			for _, id := range s.Runs {
				runs = append(runs, map[string]string{"id": id, "status": "waiting_user"})
			}
		}
		if asked != "" {
			marked, err := markedRuns(asked)
			if err != nil {
				return err
			}
			runs = append(runs, marked...)
		}
		return out.Encode(runs)
	case "serve stop":
		if served(db) == 0 || s.IgnoreStop {
			return nil
		}
		if err := os.WriteFile(db+".stop", nil, 0o600); err != nil {
			return err
		}
		// Until the lock is free, not only the process ID gone from the file:
		// a daemon empties that before it lets go.
		for deadline := time.Now().Add(5 * time.Second); locked(db + ".serve.lock"); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				return errors.New("still stopping")
			}
		}
	default:
		return fmt.Errorf("unexpected: %v", args)
	}
	return nil
}

// Viewer listens on the control socket as a viewer does, until told to stop.
// It names the address FAKE_VIEWER_URL holds, when it holds one.
func Viewer(socket string) error {
	if socket == "" {
		return errors.New("no control socket")
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer l.Close()
	fmt.Println("ready")
	timer := time.AfterFunc(2*time.Minute, func() { l.Close() })
	defer timer.Stop()
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		line, _ := bufio.NewReader(io.LimitReader(c, 64)).ReadString('\n')
		stop := line == fmt.Sprintf("stop %d\n", os.Getpid())
		if stop || line == "status\n" {
			answer := map[string]any{"pid": os.Getpid(), "retires_in_ms": 1000}
			if url := os.Getenv("FAKE_VIEWER_URL"); url != "" {
				answer["url"] = url
			}
			_ = json.NewEncoder(c).Encode(answer)
		}
		c.Close()
		if stop {
			return nil
		}
	}
}
