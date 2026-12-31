package install

// Centurion copies and restores its own database, with `db backup` and `db
// restore`; this is how lgs calls them. An older Centurion may have neither, so
// the program is one of a release at hand that answers.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/locusipse/legatus/internal/tool"
)

const (
	restoreFormat = "centurion.db-restore.v1"
	backupFormat  = "centurion.db-backup.v1"
)

// A dbTool is a centurion program that has the commands.
type dbTool struct {
	program string
	env     []string
	d       databases
	// locks are the two lock files of the database, held by lgs, or none.
	locks []*os.File
}

// checked is what `db restore --check` says.
type checked struct {
	Format  string `json:"format"`
	Backups []struct {
		Folder  string `json:"folder"`
		Version string `json:"version"`
		Sound   bool   `json:"sound"`
		Problem string `json:"problem"`
		Room    bool   `json:"room"`
		Made    string `json:"made"`
	} `json:"backups"`
	// Standing is sound, damaged, unknown or none, and Version is the
	// Centurion that last used what stands.
	Standing string `json:"standing"`
	Version  string `json:"standing_version"`
}

// unfinished is a restore that did not end.
type unfinished struct {
	From     string `json:"from"`
	For      string `json:"for"`
	SetAside string `json:"set_aside"`
}

type backedUp struct {
	Format  string `json:"format"`
	Folder  string `json:"folder"`
	Version string `json:"version"`
}

// run runs one db command with --json and reads its answer into v, which also a
// command that refuses may print. It returns what the command said beside it.
func (t dbTool) run(ctx context.Context, apart bool, v any, args ...string) (string, error) {
	argv := append([]string{"--daemon", "never", "--database", t.d.Name, "--json", "db"}, args...)
	// --status and --check take no lock.
	if len(t.locks) == 2 && !slices.Contains(args, "--check") && !slices.Contains(args, "--status") {
		argv = append(argv, "--serve-lock-fd", "3", "--work-lock-fd", "4")
	}
	cmd := exec.CommandContext(ctx, t.program, argv...)
	cmd.ExtraFiles = t.locks
	cmd.Env = t.env
	// Ctrl-C ends the processes of the terminal's group. A restore that has
	// begun is left to end.
	if apart {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	read := json.Unmarshal(out, v)
	if err != nil {
		why := tool.Line(said.String(), saidBytes)
		if why == "" {
			why = err.Error()
		}
		return "", errors.New(why)
	}
	if read != nil {
		return "", fmt.Errorf("%s does not answer %s as lgs reads it", t.program, args[0])
	}
	return said.String(), nil
}

func (t dbTool) check(ctx context.Context) (checked, error) {
	var c checked
	_, err := t.run(ctx, false, &c, "restore", "--check")
	// It exits 1 when no backup can be put back, and says the rest all the same.
	if c.Format == restoreFormat {
		return c, nil
	}
	if err == nil {
		err = fmt.Errorf("%s does not say what stands", t.program)
	}
	return c, err
}

func (t dbTool) status(ctx context.Context) (*unfinished, error) {
	var r struct {
		Format     string      `json:"format"`
		Unfinished *unfinished `json:"unfinished"`
	}
	if _, err := t.run(ctx, false, &r, "restore", "--status"); err != nil {
		return nil, err
	}
	if r.Format != restoreFormat {
		return nil, fmt.Errorf("%s does not say whether a restore is unfinished", t.program)
	}
	return r.Unfinished, nil
}

func (t dbTool) backup(ctx context.Context) (backedUp, string, error) {
	var b backedUp
	said, err := t.run(ctx, false, &b, "backup")
	if err == nil && (b.Format != backupFormat || b.Folder == "") {
		err = fmt.Errorf("%s does not say where the backup is", t.program)
	}
	return b, said, err
}

// migrations is what `db status` says of the engine's migrations.
func (t dbTool) migrations(ctx context.Context) ([]byte, error) {
	var all json.RawMessage
	_, err := t.run(ctx, false, &all, "status")
	return all, err
}

// unapplied says whether an answer of `db status` names a migration that is
// still to be applied.
func unapplied(answer []byte, err error) bool {
	var all []struct {
		Applied *bool `json:"applied"`
	}
	if err != nil || json.Unmarshal(answer, &all) != nil {
		return false
	}
	for _, m := range all {
		if m.Applied != nil && !*m.Applied {
			return true
		}
	}
	return false
}

// restore puts the backup in from in place, or with "" finishes the restore
// that is unfinished. It returns where what stood is, or "".
func (t dbTool) restore(ctx context.Context, from string) (string, error) {
	args := []string{"restore", "--yes"}
	if from != "" {
		args = append(args, "--from", from)
	}
	var r struct {
		Done     bool   `json:"done"`
		SetAside string `json:"set_aside"`
	}
	if _, err := t.run(ctx, true, &r, args...); err != nil {
		return "", err
	}
	if !r.Done {
		return "", fmt.Errorf("%s does not say that the restore is done", t.program)
	}
	return r.SetAside, nil
}
