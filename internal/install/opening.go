package install

// A new Centurion reads nothing of a database that an earlier one wrote: a
// command that only lists refuses, until a command of the new one has written.
// So after an update that copied the database, lgs has the new one bring it up
// to date. That starts no daemon and runs nothing: what waited, or was cut off,
// still does. Never without the copy, which is the way back.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/tool"
)

// openDatabase has the installed Centurion bring the database up to date, once
// backup was made of it, and returns what is to be said of it and of the runs.
// Cut off or failed, it is done again by the next update, after a new backup.
func (in *Installer) openDatabase(ctx context.Context, m release.Manifest, d databases, backup string) []string {
	if reached("open") != nil {
		return nil
	}
	if out, err := in.installedCenturion(ctx, d, "db", "migrate"); err != nil {
		return []string{
			fmt.Sprintf("release %s is installed, but its Centurion could not open the database: %v %s", m.Release, err, tool.Line(string(out), saidBytes)),
			"its runs cannot be listed until it is open. Run 'lgs update' to try again. The database as it was is backed up in " + backup +
				"; going back to the release before, with 'lgs update --release <name>', puts it back",
		}
	}
	return in.waitingRuns(ctx, d)
}

// The most waiting runs that are named.
const namedRuns = 10

// waitingRuns names the runs that have not ended, and says what starts them.
func (in *Installer) waitingRuns(ctx context.Context, d databases) []string {
	out, err := in.installedCenturion(ctx, d, "--json", "run", "list")
	var runs []struct{ ID, Status string }
	if err != nil || json.Unmarshal(out, &runs) != nil {
		return []string{"cannot tell which runs wait; 'lgs' alone shows them"}
	}
	if len(runs) == 0 {
		return nil
	}
	var named []string
	for _, r := range runs[:min(len(runs), namedRuns)] {
		named = append(named, tool.Line(r.ID, saidBytes)+" ("+tool.Line(r.Status, 40)+")")
	}
	if len(runs) > namedRuns {
		named = append(named, "and more")
	}
	return []string{
		"runs that have not ended: " + strings.Join(named, ", "),
		"lgs started none of them. They go on when Centurion's daemon next starts, such as with 'lgs follow <run>' or 'lgs build'",
	}
}

// installedCenturion runs a command of the installed Centurion on the databases,
// with no daemon.
func (in *Installer) installedCenturion(ctx context.Context, d databases, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, in.path("bin", "centurion"), append([]string{"--daemon", "never"}, args...)...)
	cmd.WaitDelay = time.Second
	cmd.Env = in.databaseEnv(d)
	var errs strings.Builder
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		return []byte(errs.String()), err
	}
	return out, nil
}
