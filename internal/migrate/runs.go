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
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/rejoin"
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

// oldRun is an unfinished run of the old install, and the database that holds
// it where that is not the configured one.
type oldRun struct {
	service.Run
	database, principal string
}

// named refuses a CENTURION_DATABASE that names a database of the old install:
// the copy holds that one while it runs, so it would seem to be at work.
func (m *Import) named() error {
	env := os.Getenv("CENTURION_DATABASE")
	if env == "" || env == ":memory:" {
		return nil
	}
	db, err := filepath.Abs(env)
	if err != nil {
		return err
	}
	if !inside(resolve(db), m.Old.Dir) {
		return nil
	}
	return fmt.Errorf("CENTURION_DATABASE names %s, a database of the old install %s, which the copy holds while it runs; "+
		"unset CENTURION_DATABASE and run this again. Nothing was copied", env, m.Old.Path)
}

// storeNamed refuses a CENTURION_STORE: the copy takes the store from beside
// its database, and new programs would go on writing to the named one.
func (m *Import) storeNamed(configured string) error {
	env := os.Getenv("CENTURION_STORE")
	if env == "" {
		return nil
	}
	store, err := filepath.Abs(env)
	if err != nil {
		return err
	}
	beside := filepath.Join(m.Old.Path, strings.TrimSuffix(configured, filepath.Ext(configured))+"-store.db")
	way := "unset CENTURION_STORE"
	if configured == "" {
		way = "put what you want to keep of it, with its -wal and -shm files, beside the database yourself, where none of " +
			"these lie already, and unset CENTURION_STORE"
	} else if !sameFolder(store, beside) {
		// A -wal left beside the place would be read as part of the copy.
		way = "with nothing at work on either, copy it to " + beside + " with its -wal and -shm files where it has them; " +
			"first move away " + beside + ", " + beside + "-wal and " + beside + "-shm where there are any (where there is a " +
			"store already, keep the one with your records). Then unset CENTURION_STORE"
	}
	return fmt.Errorf("CENTURION_STORE names Centurion's store, %s, which the copy does not take with it; %s and run this again. "+
		"Nothing was copied", env, way)
}

// finished refuses the move while a run of the old install has not ended: a
// run that is in both installs could be answered in both and act twice. Every
// copied database is asked; one outside the old install is not copied. The
// centurion being installed is asked where it can say, and else the old one.
// Backups and the databases of evals never refuse, and are named.
func (m *Import) finished(ctx context.Context, centurion, staging, configured string, databases []string) error {
	// The configured database is asked whatever it looks like.
	if configured != "" && !slices.Contains(databases, configured) {
		databases = append(databases, configured)
	}
	joins := centurion != "" && rejoin.Offered(ctx, centurion, staging)
	stores := map[string]bool{}
	for _, rel := range databases {
		stores[strings.TrimSuffix(rel, filepath.Ext(rel))+"-store.db"] = true
	}
	m.joins = nil
	var runs []oldRun
	var left []string
	for _, rel := range databases {
		apart := rel != configured && aside(staging, rel)
		// A store is asked about, and joined, with its database.
		if !apart && !stores[rel] {
			if _, err := os.Stat(filepath.Join(staging, rel)); err == nil {
				m.joins = append(m.joins, rel)
			}
		}
		var found []oldRun
		var err error
		switch {
		case !joins:
			found, err = m.oldRuns(ctx, staging, rel)
		case !stores[rel]:
			found, err = m.newRuns(ctx, centurion, staging, rel)
		}
		switch {
		case apart:
			if err != nil || len(found) > 0 {
				left = append(left, textual.Line(rel, 200))
			}
			continue
		case err != nil:
			return fmt.Errorf("cannot tell whether %s holds unfinished runs, so nothing was copied: %w", filepath.Join(m.Old.Path, rel), err)
		}
		for _, r := range found {
			if rel != configured {
				r.database = filepath.Join(m.Old.Path, rel)
			}
			runs = append(runs, r)
		}
	}
	if err := m.refusal(runs); err != nil {
		return err
	}
	if len(left) > 0 {
		m.say("copied as they are, though backups and eval databases among them hold unfinished runs, or could not be asked: %s",
			strings.Join(left, ", "))
	}
	return nil
}

// newRuns is what the centurion being installed says of one copied database:
// the unfinished runs of every principal.
func (m *Import) newRuns(ctx context.Context, centurion, staging, rel string) ([]oldRun, error) {
	db := filepath.Join(staging, rel)
	if info, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) || (err == nil && info.Size() == 0) {
		return nil, nil
	}
	report, err := rejoin.Check(ctx, centurion, staging, db)
	if errors.Is(err, rejoin.ErrNotEngine) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []oldRun
	for _, r := range report.Unfinished {
		runs = append(runs, oldRun{Run: service.Run{ID: r.ID, Status: r.State}, principal: r.Principal})
	}
	// The old database is held by this move, so that refusal says nothing.
	if r := report.Refusal; len(runs) == 0 && r != nil && r.Code != rejoin.HeldElsewhere {
		return nil, fmt.Errorf("the copy is refused by Centurion:\n  %s", r.Lines())
	}
	return runs, nil
}

// oldRuns are the unfinished runs the old centurion lists.
func (m *Import) oldRuns(ctx context.Context, staging, rel string) ([]oldRun, error) {
	found, err := m.ask(ctx, staging, rel)
	var runs []oldRun
	for _, r := range found {
		runs = append(runs, oldRun{Run: r})
	}
	return runs, err
}

// daemonRuns is the refusal when a running daemon of the old install has
// unfinished runs, so that it was not stopped.
func (m *Import) daemonRuns(configured string, running *service.Unfinished) error {
	database := running.Database
	if configured != "" && database != "" && sameFolder(database, filepath.Join(m.Old.Dir, configured)) {
		database = ""
	}
	var runs []oldRun
	for _, r := range running.Runs {
		runs = append(runs, oldRun{Run: r, database: database})
	}
	return m.refusal(runs)
}

// command is the old centurion as a person runs it on the old install.
func (m *Import) command() string {
	program := filepath.Join("bin", "centurion")
	if rel, err := filepath.Rel(m.Old.Dir, m.oldCLI()); err == nil {
		if _, err := os.Stat(m.oldCLI()); err == nil {
			program = rel
		}
	}
	return "env CENTURION_HOME=" + textual.ShellWord(m.Old.Path) + " " + textual.ShellWord(filepath.Join(m.Old.Path, program))
}

// oldAlone says that the old install is reached with its own program only.
func (m *Import) oldAlone() string {
	return "Do not use the new centurion on " + m.Old.Path + ": it would bring the old database up to date, and the old one " +
		"could not read it again."
}

// refusal names the runs and the commands of the old install that end them, or
// is nil when there are none.
func (m *Import) refusal(runs []oldRun) error {
	if len(runs) == 0 {
		return nil
	}
	old := m.command()
	var b strings.Builder
	fmt.Fprintf(&b, "%s has %d unfinished run(s), so nothing was copied: a run in both installs could be answered in both and "+
		"act twice. Answer or cancel each with the old Centurion, then run this again. %s", m.Old.Path, len(runs), m.oldAlone())
	for i, r := range runs {
		command := old
		another := r.principal != "" && r.principal != "local"
		if another {
			command += " --principal " + textual.ShellWord(textual.Line(r.principal, 80))
		}
		if r.database != "" {
			command += " --database " + textual.ShellWord(r.database)
		}
		if i == listedRuns {
			fmt.Fprintf(&b, "\n  and %d more, which 'run list' shows, such as: %s run list", len(runs)-i, command)
			break
		}
		// What the database says is not trusted with the terminal.
		name := textual.Line(r.ID, 80)
		id := textual.ShellWord(name)
		fmt.Fprintf(&b, "\n  %s (%s)", name, textual.Line(r.Status, 40))
		// Only a run that waits for a person asks something.
		if r.Status == "waiting_user" {
			fmt.Fprintf(&b, "\n    see what it asks: %s gate list %s", command, id)
			if !another {
				fmt.Fprintf(&b, "\n    answer it:        %s gate approve %s (or gate reject %s --reason TEXT)", command, id, id)
			}
			fmt.Fprintf(&b, "\n    if it is no gate: %s interaction list", command)
			if another {
				// gate approve refuses a principal that is no person.
				fmt.Fprintf(&b, "\n    no command to answer it is printed: Centurion answers a gate only for a principal that it maps "+
					"to a person, and lgs cannot tell whether it maps %s to one", textual.Line(r.principal, 80))
			}
		} else {
			fmt.Fprintf(&b, "\n    see it:           %s run show %s", command, id)
		}
		fmt.Fprintf(&b, "\n    or cancel it:     %s run cancel %s", command, id)
	}
	if info, err := os.Stat(m.oldCLI()); err != nil || info.Mode()&0o111 == 0 {
		fmt.Fprintf(&b, "\nThere is no working centurion in %s to run these with: install the old release again, or start empty "+
			"with --fresh, which leaves that folder as it is.", m.Old.Path)
	}
	return errors.New(b.String())
}

// ask is where the unfinished runs of one copied database come from: the old
// centurion, with no daemon, which lists those of the local principal. It
// writes its tables into whatever database it is asked about, so it is asked
// about a copy that is thrown away. A database that was never written has no
// runs.
func (m *Import) ask(ctx context.Context, staging, rel string) (runs []service.Run, err error) {
	db := filepath.Join(staging, rel)
	info, err := os.Stat(db)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.Size() == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp(staging, "ask-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	asked := filepath.Join(scratch, filepath.Base(db))
	for _, suffix := range []string{"", "-wal", "-journal"} {
		if err := copyFile(db+suffix, asked+suffix, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return listRuns(ctx, m.oldCLI(), staging, asked)
}

func listRuns(ctx context.Context, cli, home, db string) ([]service.Run, error) {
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
