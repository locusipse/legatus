package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// How long one command of centurion may take, and how long a daemon gets to
// notice that its viewers have gone or that its last work has ended.
var (
	commandWait = 35 * time.Second
	settleWait  = 3 * time.Second
)

const daemonName = "centuriond"

type daemonStatus struct {
	PID       int               `json:"pid"`
	Mode      string            `json:"mode"`
	Reason    string            `json:"reason"`
	Remaining *int64            `json:"retires_in_ms"`
	Holds     []json.RawMessage `json:"holds"`
}

// daemon returns the daemon, or the run without one, that has the home's
// database locked. With no lock held it asks nothing.
func (s Set) daemon(ctx context.Context) ([]Service, error) {
	db, err := Database(s.Centurion)
	if err != nil {
		return nil, fmt.Errorf("find the Centurion database: %w", err)
	}
	served, err := Locked(db + ".serve.lock")
	if err != nil {
		return nil, err
	}
	working, err := Locked(db + ".centuriond.lock")
	if err != nil {
		return nil, err
	}
	v := Service{Tool: "centurion", Name: daemonName}
	switch {
	case !served && !working:
		return nil, nil
	case !served:
		v.Name = "a centurion run without a daemon"
		v.PID = leadingPID(db + ".centuriond.lock")
		v.State = "it is working on " + db + "; wait for it to end"
		return []Service{v}, nil
	}
	v.PID = leadingPID(db + ".serve.lock")
	if s.CLI == "" || !isProgram(s.CLI) {
		v.State = "unverified: there is no centurion program to ask about " + db
		return []Service{v}, nil
	}
	v.Anyway = strconv.Quote(s.CLI) + " serve stop, with CENTURION_HOME=" + strconv.Quote(s.Centurion)
	if s.Follow {
		v.Anyway = "lgs centurion serve stop"
	}
	v.Anyway += " (" + turnLost + ")"
	d, ok, err := s.status(ctx)
	switch {
	case err != nil:
		v.State = "unverified: " + err.Error()
		return []Service{v}, nil
	case !ok:
		return nil, nil
	}
	v.PID, v.State = d.PID, d.state()
	v.stop = s.stopDaemon
	return []Service{v}, nil
}

func (d daemonStatus) state() string {
	state := d.Mode + ", " + d.Reason
	if d.Remaining != nil {
		state = fmt.Sprintf("%s, idle, exits in %s", d.Mode, (time.Duration(*d.Remaining) * time.Millisecond).Round(time.Second))
	}
	if n := len(d.Holds); n > 0 {
		state += fmt.Sprintf(", %d hold(s)", n)
	}
	return state
}

// busy says why stopping the daemon could interrupt work, or "".
func (d daemonStatus) busy() string {
	switch {
	case d.Mode == "long_running":
		return "a daemon started by hand does not say whether it is working"
	case d.Mode != "on_demand" || d.Holds == nil:
		return "it did not say whether it is working"
	case len(d.Holds) > 0:
		return fmt.Sprintf("it is held by %d client(s)", len(d.Holds))
	case d.Reason != "within_cooldown" && d.Reason != "none":
		return "it is busy (" + d.Reason + ")"
	}
	return ""
}

// centurion runs a command of this home's centurion. CENTURION_ variables of
// the caller are dropped, so it cannot reach another home's daemon.
func (s Set) centurion(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.CLI, append([]string{"--daemon", "join", "--json"}, args...)...)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CENTURION_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "CENTURION_HOME="+s.Centurion)
	if s.database != "" {
		cmd.Env = append(cmd.Env, "CENTURION_DATABASE="+s.database)
	}
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("centurion %s: %w %s", strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return nil, fmt.Errorf("centurion %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// status asks for the daemon's status; ok is false when none serves.
func (s Set) status(ctx context.Context) (d daemonStatus, ok bool, err error) {
	out, err := s.centurion(ctx, "serve", "status")
	if err != nil {
		return d, false, err
	}
	var r struct {
		Served *bool
		Daemon daemonStatus
	}
	if json.Unmarshal(out, &r) != nil || r.Served == nil || (*r.Served && r.Daemon.PID <= 0) {
		return d, false, errors.New("unrecognized daemon status")
	}
	return r.Daemon, *r.Served, nil
}

// A Run is a run that has not ended.
type Run struct{ ID, Status string }

// unfinished is the runs that have not ended. centurion reads them from the
// database, which it refuses to do beside a daemon of another version, as one
// left running by an update. That daemon is then asked itself.
func (s Set) unfinished(ctx context.Context) ([]Run, error) {
	out, err := s.centurion(ctx, "run", "list")
	if err != nil {
		if s.Ask == nil {
			return nil, err
		}
		db, derr := Database(s.Centurion)
		if derr != nil {
			return nil, errors.Join(err, derr)
		}
		runs, aerr := s.Ask(ctx, db)
		if aerr != nil {
			return nil, fmt.Errorf("%w; and the daemon could not be asked: %v", err, aerr)
		}
		return runs, nil
	}
	var runs []Run
	if json.Unmarshal(out, &runs) != nil || runs == nil {
		return nil, errors.New("cannot tell whether runs are unfinished")
	}
	return runs, nil
}

// turnLost is what stopping a daemon at work costs.
const turnLost = "a model turn under way is lost and still paid, so waiting for the run to end is the safe way"

// Unfinished is the refusal to stop a daemon while runs of it have not ended.
type Unfinished struct {
	Runs     []Run
	Database string // the daemon's, or "" for the configured one
}

func (u *Unfinished) Error() string {
	return fmt.Sprintf("%d unfinished run(s), including %s (%s)", len(u.Runs), u.Runs[0].ID, u.Runs[0].Status)
}

// advised is a refusal that says what to do about it.
type advised string

func (a advised) Error() string { return string(a) }

// stopDaemon stops the daemon with its own command when it is idle and no
// run is unfinished.
func (s Set) stopDaemon(ctx context.Context) error {
	if serves, err := s.idle(ctx); err != nil || !serves {
		return err
	}
	runs, err := s.unfinished(ctx)
	if err != nil {
		return err
	}
	if len(runs) > 0 {
		unfinished := &Unfinished{Runs: runs, Database: s.database}
		if !s.Follow {
			return unfinished
		}
		refusal := unfinished.Error()
		return advised(fmt.Sprintf("%s; answer it first with 'lgs follow %s', or stop it with 'lgs follow --stop %s'; "+
			"to stop the daemon anyway, run 'lgs centurion serve stop': an unfinished run goes on under the next daemon, but "+turnLost,
			refusal, runs[0].ID, runs[0].ID))
	}
	if _, err := s.centurion(ctx, "serve", "stop"); err != nil {
		return err
	}
	db, err := Database(s.Centurion)
	if err != nil {
		return err
	}
	held, err := Locked(db + ".serve.lock")
	if err != nil {
		return err
	}
	if held {
		return errors.New("its stop command returned but the database is still served")
	}
	return nil
}

// leadingPID reads the process ID a lock file records, "N" or "pid N (what)".
// It is shown to the person and never signalled.
func leadingPID(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0
	}
	fields := strings.Fields(strings.TrimPrefix(string(data), "pid "))
	if len(fields) == 0 {
		return 0
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	return pid
}

func isProgram(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode()&fs.ModeType == 0 && st.Mode()&0o111 != 0
}

// Quiet stops the daemon that serves database when it is not at work, and
// holds the locks a daemon and a run without one take, so that nothing writes
// the database until release is called. Runs that wait, such as at a gate, are
// kept in the database and do not stand in the way.
func (s Set) Quiet(ctx context.Context, database string) (locks []*os.File, release func(), err error) {
	served, err := s.atWork(ctx, database)
	if err == nil && served {
		if _, err = s.centurion(ctx, "serve", "stop"); err != nil {
			err = cannotStop(err)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	var held []*os.File
	release = func() {
		for _, f := range held {
			f.Close()
		}
	}
	for _, lock := range []string{database + ".serve.lock", database + ".centuriond.lock"} {
		f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE, 0o600)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, release, nil // no folder: nothing has served it
		}
		if err != nil {
			release()
			return nil, nil, err
		}
		held = append(held, f)
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			release()
			return nil, nil, runAtWork(database, lock)
		}
	}
	return held, release, nil
}

// AtWork says why Quiet would refuse database, or returns nil. It stops nothing
// and writes nothing.
func (s Set) AtWork(ctx context.Context, database string) error {
	served, err := s.atWork(ctx, database)
	if err != nil || served {
		return err
	}
	lock := database + ".centuriond.lock"
	working, err := Locked(lock)
	if err == nil && working {
		err = runAtWork(database, lock)
	}
	return err
}

// atWork says whether a daemon serves database, and fails when stopping it
// would interrupt work.
func (s Set) atWork(ctx context.Context, database string) (served bool, err error) {
	served, err = Locked(database + ".serve.lock")
	if err != nil || !served {
		return false, err
	}
	if s.CLI == "" || !isProgram(s.CLI) {
		return false, fmt.Errorf("a daemon serves %s and there is no centurion program to ask about it; stop it", database)
	}
	s.database = database
	served, err = s.idle(ctx)
	if err != nil {
		return false, cannotStop(err)
	}
	return served, nil
}

func cannotStop(err error) error {
	return fmt.Errorf("cannot stop the daemon of Centurion: %w; finish or stop the work, or run 'lgs centurion serve stop' (an unfinished run goes on under the next daemon, but "+turnLost+")", err)
}

func runAtWork(database, lock string) error {
	return fmt.Errorf("a run is at work on %s (%s is held); wait for it to end", database, lock)
}

// idle says whether a daemon answers, once what passes in a moment has passed,
// and fails when it is at work.
func (s Set) idle(ctx context.Context) (serves bool, err error) {
	deadline := time.Now().Add(settleWait)
	for {
		d, ok, err := s.status(ctx)
		if err != nil || !ok {
			return false, err
		}
		why := d.busy()
		if why == "" {
			return true, nil
		}
		// A viewer that has just stopped is let go a moment later, and a daemon
		// says "active_work" for about a second after its last work has ended.
		passing := len(d.Holds) > 0 || d.Reason == "request_in_flight" || d.Reason == "active_work"
		if !passing || time.Now().After(deadline) {
			if len(d.Holds) > 0 {
				why += s.Holders
			}
			return false, errors.New(why)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
