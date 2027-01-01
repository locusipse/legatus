package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/locusipse/legatus/internal/install"
	"github.com/locusipse/legatus/internal/migrate"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	copyFlag  = "--copy-from-centurion"
	freshFlag = "--fresh"
)

// terminal returns where to read an answer from, or nil when nobody is there
// to give one. Tests replace it.
var terminal = func() io.Reader {
	if tool.IsTerminal(os.Stdin.Fd()) && tool.IsTerminal(os.Stderr.Fd()) {
		return os.Stdin
	}
	return nil
}

// oldInstall decides what an install does about one under ~/.centurion, and
// sets in.Import when something is to be done. It changes nothing: a choice
// the person has not made ends the run here.
func (a *app) oldInstall(in *install.Installer, copyOld, fresh bool) error {
	if copyOld && fresh {
		return fmt.Errorf("%w: %s and %s exclude each other", errUsage, copyFlag, freshFlag)
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the user's home directory: %w", err)
	}
	old, err := migrate.Find(user, in.Home)
	if err != nil {
		return err
	}
	if old == nil {
		if copyOld {
			return fmt.Errorf("there is no install under %s to copy; nothing was changed", filepath.Join(user, ".centurion"))
		}
		return nil
	}
	record, err := migrate.ReadRecord(in.Home)
	if err != nil {
		return err
	}
	if record != nil && record.Copied {
		a.say("%s was copied on %s; it is not copied again, so nothing newer is overwritten", record.From, record.At)
		return nil
	}
	held, err := migrate.HoldsData(filepath.Join(in.Home, "centurion"), install.DefaultConfig)
	if err != nil {
		return err
	}
	switch {
	case held && copyOld:
		return fmt.Errorf("%s already holds data, so %s was not copied over it; nothing was changed", filepath.Join(in.Home, "centurion"), old.Path)
	case held:
		a.say("%s keeps its own data; the install at %s was not copied", filepath.Join(in.Home, "centurion"), old.Path)
		return nil
	case record != nil && !copyOld:
		return nil // started fresh before
	case !copyOld && !fresh:
		if copyOld, err = a.ask(old.Path, in.Home); err != nil {
			return err
		}
		// The answer holds if lgs replaces itself and starts again.
		a.args = append(a.args, copyFlag)
	}
	imp := &migrate.Import{
		Old: *old, Home: in.Home, Copy: copyOld, Say: a.say, DefaultConfig: install.DefaultConfig,
		// Where ctrn kept its records before it moved them into the home.
		Sessions: []string{filepath.Join(user, ".config", "ctrn")},
	}
	if _, err := os.Stat(filepath.Join(user, ".forma")); err == nil && os.Getenv("FORMA_HOME") == "" {
		a.say("%s is not copied: Forma run from this install uses %s; set FORMA_HOME to keep using yours",
			filepath.Join(user, ".forma"), filepath.Join(in.Home, "forma"))
	}
	in.Import = imp
	return nil
}

// untold says the last words of a copy whose own run was cut off before it
// said them.
func (a *app) untold(home string) {
	user, err := os.UserHomeDir()
	if err != nil {
		return
	}
	old, err := migrate.Find(user, home)
	if err == nil && old != nil {
		err = migrate.Tell(*old, home, a.say)
	}
	if err != nil {
		a.say("%v", err)
	}
}

// ask asks whether to copy the old install. Anything but yes ends the run.
func (a *app) ask(path, home string) (bool, error) {
	choose := fmt.Sprintf("run it again with %s to copy its data and settings, or %s to start empty", copyFlag, freshFlag)
	in := terminal()
	if in == nil {
		return false, fmt.Errorf("found an install at %s; %s. Nothing was changed", path, choose)
	}
	fmt.Fprintf(a.stderr, "lgs: found an install at %s.\n"+
		"Its services are stopped and its data and settings copied into %s. The old folder stays until you delete it.\n"+
		"Copy it? [yes/no] ", path, home)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read the answer: %w", err)
	}
	if answer := strings.ToLower(strings.TrimSpace(line)); answer == "yes" || answer == "y" {
		return true, nil
	}
	return false, fmt.Errorf("nothing was changed; %s", choose)
}
