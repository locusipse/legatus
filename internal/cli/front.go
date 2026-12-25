package cli

// lgts alone: the screen.

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/screen"
	"github.com/locusipse/legatus/internal/tool"
)

// modifyOtherKeysOff puts back the terminal's own way of reporting keys held
// with Ctrl and others.
const modifyOtherKeysOff = "\x1b[>4m"

// onTerminal reports whether a person is here: standard input and out are
// both a terminal that can draw.
func onTerminal(out io.Writer) bool {
	f, ok := out.(*os.File)
	return ok && tool.IsTerminal(os.Stdin.Fd()) && tool.IsTerminal(f.Fd()) && os.Getenv("TERM") != "dumb"
}

// front shows the screen of an install, and returns the exit code. It opens
// nothing where there is none.
func (a *app) front(ctx context.Context) int {
	self, dir, err := locate()
	if err == nil {
		_, err = manifest.Read(dir)
	}
	switch {
	case errors.Is(err, manifest.ErrNotInstalled):
		a.say("%v; to install, run 'lgts install' ('lgts --help' lists the commands)", err)
		return ExitFailed
	case err != nil:
		a.say("error: %v", err)
		return ExitFailed
	}
	c, err := a.work()
	if err != nil {
		a.say("error: %v", err)
		return ExitFailed
	}
	source := &screen.Source{
		Home: dir, Self: self,
		Runs: c.Runs, StartDaemon: c.StartDaemon,
		Services: serviceSet(dir), Unseen: unseen,
	}
	// Ctrl-C is the screen's to take, and a program's while one has the
	// terminal: it does not end the screen.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err = source.Show(ctx, os.Stdin, a.stdout.(*os.File))
	if ctx.Err() != nil {
		// Asked to stop while another program had the terminal, the screen
		// takes it back and ends without undoing its keyboard mode.
		_, _ = io.WriteString(a.stdout, modifyOtherKeysOff)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		a.say("error: %v", err)
		return ExitFailed
	}
	return ExitOK
}
