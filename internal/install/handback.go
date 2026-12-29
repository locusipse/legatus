package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/home"
)

// olderName is the file of the home an older lgs is run from. bin/lgs stays
// this one until that lgs has switched, so that a hand over that fails leaves
// the lgs that knows the database.
const olderName = ".older-lgs"

// HandBack runs cmd, the older lgs that installs its release, and then settles
// the database. A signal that would end lgs ends it only after that; the older
// lgs gets it as usual.
func (in *Installer) HandBack(ctx context.Context, cmd *exec.Cmd) error {
	defer os.Remove(in.path(olderName))
	// The older lgs cannot tell its home by the file it runs from.
	cmd.Env = append(cmd.Environ(), home.Env+"="+in.Home)
	// Caught, not ignored: a program inherits what is ignored.
	caught := make(chan os.Signal, 1)
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGHUP, syscall.SIGTERM} {
		if !signal.Ignored(s) {
			signal.Notify(caught, s)
		}
	}
	defer signal.Stop(caught)
	in.say("handing over to the older lgs. If this is cut off, run 'lgs update', then go back again")
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("run %s: %w", cmd.Path, err)
	}
	err = errors.Join(err, in.Settle(ctx))
	signal.Stop(caught)
	select {
	case s := <-caught:
		if err != nil {
			in.say("%v", err)
		}
		if sig, ok := s.(syscall.Signal); ok && syscall.Kill(os.Getpid(), sig) == nil {
			time.Sleep(time.Second)
		}
		return errors.Join(err, fmt.Errorf("stopped by %v", s))
	default:
		return err
	}
}
