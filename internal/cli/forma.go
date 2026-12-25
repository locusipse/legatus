package cli

// A command of forma that asks the person, run in this terminal.

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

var errStopped = errors.New("it was stopped")

// interrupts takes the signals of a stop while forma runs in this terminal: an
// interrupt is forma's to handle. The runner runs forma with args, and after a
// stop starts no other. release gives the signals back.
func (a *app) interrupts(forma string) (runner func(args []string) (int, error), release func()) {
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return func(args []string) (int, error) {
		select {
		case <-interrupted:
			return 0, errStopped
		default:
		}
		cmd := exec.Command(forma, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, a.stdout, a.stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode(), nil
		}
		return 0, err
	}, func() { signal.Stop(interrupted) }
}
