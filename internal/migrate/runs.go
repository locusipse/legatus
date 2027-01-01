package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/textual"
)

// listedRuns is how many unfinished runs a refusal names.
const listedRuns = 20

// oldCLI is the centurion of the old install.
func (m *Import) oldCLI() string {
	cli := filepath.Join(m.Old.Dir, "bin", "centurion")
	if _, err := os.Stat(cli); err != nil {
		cli = filepath.Join(m.Old.Dir, "current", "centurion", "bin", "centurion")
	}
	return cli
}

// finished refuses the move while a run of the old install has not ended: a
// run that is in both installs could be answered in both and act twice. The
// old centurion reads the runs from the copy, so that it writes nothing to the
// old install.
func (m *Import) finished(ctx context.Context, staging, rel, outside string) error {
	db := outside
	if db == "" {
		db = filepath.Join(staging, rel)
	}
	runs, err := unfinishedRuns(ctx, m.oldCLI(), staging, db)
	if err != nil {
		return fmt.Errorf("cannot tell whether %s has unfinished runs, so nothing was copied: %w", m.Old.Path, err)
	}
	if len(runs) == 0 {
		return nil
	}
	old := "env CENTURION_HOME=" + textual.ShellWord(m.Old.Path) + " " +
		textual.ShellWord(filepath.Join(m.Old.Path, "bin", "centurion"))
	var b strings.Builder
	fmt.Fprintf(&b, "%s has %d unfinished run(s), so nothing was copied: a run in both installs could be answered in both and "+
		"act twice. Answer or cancel each with the old Centurion, then run this again.", m.Old.Path, len(runs))
	for i, r := range runs {
		if i == listedRuns {
			fmt.Fprintf(&b, "\n  and %d more: %s run list", len(runs)-i, old)
			break
		}
		// What the database says is not trusted with the terminal.
		name := textual.Line(r.ID, 80)
		id := textual.ShellWord(name)
		fmt.Fprintf(&b, "\n  %s (%s)", name, textual.Line(r.Status, 40))
		fmt.Fprintf(&b, "\n    see what it asks: %s gate list %s", old, id)
		fmt.Fprintf(&b, "\n    answer it:        %s gate approve %s (or gate reject %s --reason TEXT)", old, id, id)
		fmt.Fprintf(&b, "\n    or cancel it:     %s run cancel %s", old, id)
	}
	fmt.Fprintf(&b, "\nA question that is not a gate is listed by %s interaction list", old)
	return errors.New(b.String())
}

// unfinishedRuns asks centurion, with no daemon, for the runs of db that have
// not ended. A database that was never written has none.
func unfinishedRuns(ctx context.Context, cli, home, db string) ([]service.Run, error) {
	info, err := os.Stat(db)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.Size() == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "--database", db, "--daemon", "never", "--json", "run", "list")
	cmd.WaitDelay = time.Second
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CENTURION_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "CENTURION_HOME="+home)
	out, err := cmd.Output()
	// Reading may have made a shared-memory file beside the database.
	if rel, rerr := filepath.Rel(home, db); rerr == nil && filepath.IsLocal(rel) {
		if rerr := os.Remove(db + "-shm"); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return nil, rerr
		}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%s run list: %w %s", cli, err, textual.Line(strings.TrimSpace(string(exit.Stderr)), 400))
	}
	if err != nil {
		return nil, fmt.Errorf("%s run list: %w", cli, err)
	}
	var runs []service.Run
	if json.Unmarshal(out, &runs) != nil || runs == nil {
		return nil, fmt.Errorf("%s run list did not answer with a list of runs", cli)
	}
	return runs, nil
}
