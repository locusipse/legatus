package screen

// The other screens and commands, each run as a program that has the terminal
// until it ends. An ID is an argument of it, never part of a shell line.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/tool"
)

var (
	// stopWait is how long a program has to end after it is asked to.
	stopWait = 5 * time.Second
	// interruptArrives is how long a Ctrl-C is waited for before the terminal
	// goes back to the screen. The screen hears it too, and leaves when it
	// notices it only after it has the terminal again.
	interruptArrives = 200 * time.Millisecond
)

// reset leaves what a program that was killed may have left on: the other
// screen, a hidden cursor, mouse reports, pasting and colours.
const reset = "\x1b[?1049l\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[0m\r\n"

// probeWait is how long planar has to say whether it has a map.
var probeWait = 5 * time.Second

var errNoMap = errors.New("this planar has no map; 'lgts update' installs one that has")

type handover = func(ctx context.Context, in, out *os.File) error

// lgts runs a command of Legatus's own, exactly as typed, and keeps what it
// said on the screen until the person goes back.
func (s *Source) lgts(command, id string) handover {
	return func(ctx context.Context, in, out *os.File) error {
		s.forget()
		return give(ctx, in, out, true, s.Self, command, id)
	}
}

// openProject opens a project on forma's screen.
func (s *Source) openProject(id string) handover {
	return func(ctx context.Context, in, out *os.File) error {
		s.forget()
		forma, err := s.find("forma")
		if err != nil {
			return err
		}
		return give(ctx, in, out, false, forma, "project", "open", id)
	}
}

// openMap opens planar's map of projects.
func (s *Source) openMap(ctx context.Context, in, out *os.File) error {
	s.forget()
	planar, err := s.find("planar")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Asking planar for its map...")
	if stopped, err := hasMap(ctx, planar); stopped || err != nil {
		return err
	}
	return give(ctx, in, out, false, planar, "map")
}

// hasMap asks planar for the help of its map. A planar without one refuses the
// command, or answers with its own help. stopped says that the person ended the
// asking with Ctrl-C.
func hasMap(ctx context.Context, planar string) (stopped bool, err error) {
	asking, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGQUIT)
	defer stop()
	soon, cancel := context.WithTimeout(asking, probeWait)
	defer cancel()
	help, err := tool.Run(soon, nil, planar, "map", "-h")
	if err != nil {
		// The signal that ended planar may not be here yet.
		select {
		case <-asking.Done():
		case <-time.After(interruptArrives):
		}
	}
	switch {
	case ctx.Err() != nil:
		return false, ctx.Err()
	case asking.Err() != nil:
		time.Sleep(interruptArrives)
		return true, nil
	case soon.Err() != nil:
		return false, errors.New("planar did not say in time whether it has a map")
	case err == nil && !strings.HasPrefix(string(help), "planar\n"):
		return false, nil
	case err == nil || strings.Contains(err.Error(), "unknown subcommand"):
		return false, errNoMap
	}
	return false, fmt.Errorf("planar cannot show its map: %s", tool.Line(err.Error(), saidMax))
}

// give runs a program on the terminal. With pause, and whenever it fails, what
// it wrote stays until the person presses Enter. The terminal's mode is put
// back however it ended.
func give(ctx context.Context, in, out *os.File, pause bool, program string, args ...string) error {
	restore := tool.SaveTerminal(in.Fd())
	// Ctrl-C is the program's: it must not end this process.
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGQUIT)
	defer signal.Stop(interrupted)

	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopWait
	err := cmd.Run()
	restore()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch status, _ := exit.Sys().(syscall.WaitStatus); {
		case status.Signaled() && status.Signal() == syscall.SIGINT:
			time.Sleep(interruptArrives)
			err = nil // the person stopped it
		case status.Signaled():
			fmt.Fprint(out, reset)
			err = fmt.Errorf("it was ended by a signal (%v)", status.Signal())
		default:
			err = fmt.Errorf("it ended with exit code %d", exit.ExitCode())
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		fmt.Fprintf(out, "\n%v\n", err)
	}
	if pause || err != nil {
		// A Ctrl-C that was the program's is not an answer to the prompt.
		select {
		case <-interrupted:
		default:
		}
		fmt.Fprint(out, "\nPress Enter to return to the screen. ")
		if tool.AwaitEnter(ctx, in.Fd(), interrupted) {
			time.Sleep(interruptArrives)
		}
	}
	return err
}
