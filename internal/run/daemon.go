package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/service"
)

// How long a daemon has to answer, a new one on a busy machine included, and
// how often it is tried.
var (
	startWait = 30 * time.Second
	retry     = 50 * time.Millisecond
)

// idleExit is what the run contract starts a daemon with.
const idleExit = "5m"

// ops are the operations this package relies on.
var ops = []string{"run.start_bundle", "run.follow", "run.cancel", "daemon.hold", "centurion.run.get", "centurion.gate.answer"}

// daemon is where Centurion's daemon is and how to start it.
type daemon struct {
	database string
	program  string // centuriond
	client   string // said in hello
}

func (d *daemon) socket() string { return d.database + ".sock" }

// connect returns a connection, starting the daemon when nothing answers.
func (d *daemon) connect(ctx context.Context) (*conn, error) {
	deadline := time.Now().Add(startWait)
	var started time.Time
	for {
		c, err := dial(ctx, d.socket(), d.client)
		if err == nil {
			for _, op := range ops {
				if !slices.Contains(c.ops, op) {
					c.Close()
					return nil, &Error{ExitOld, "the running Centurion daemon is too old for this; run 'lgts stop centurion', then 'lgts update'"}
				}
			}
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, &Error{ExitNoDaemon, fmt.Sprintf("Centurion's daemon did not answer: %v; see %s", err, d.database+".serve.log")}
		}
		// A held lock means one is serving or starting.
		held, lerr := service.Locked(d.database + ".serve.lock")
		if lerr == nil && !held && (started.IsZero() || time.Since(started) > 2*time.Second) {
			if err := d.start(); err != nil {
				return nil, &Error{ExitNoDaemon, fmt.Sprintf("Centurion's daemon did not start: %v", err)}
			}
			started = time.Now()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retry):
		}
	}
}

// start runs the daemon in its own session, so that it outlives this program
// and its terminal.
func (d *daemon) start() error {
	if err := os.MkdirAll(filepath.Dir(d.database), 0o755); err != nil {
		return err
	}
	log, err := os.OpenFile(d.database+".serve.log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(d.program, "--database", d.database, "serve", "--idle-exit", idleExit)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
