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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/release"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

// unopenedName is the note that the installed Centurion has yet to open the
// database, and which copy was made of it before.
const unopenedName = "unopened.json"

type unopened struct {
	From      opener `json:"from"`
	Centurion string `json:"centurion"`
	Backup    string `json:"backup"`
	Kind      string `json:"kind"`
}

// The most waiting runs that are named.
const namedRuns = 10

// note is the note as it is, or nil.
func (in *Installer) note() []byte {
	data, err := os.ReadFile(in.path(copiesDir, unopenedName))
	if err != nil {
		return nil
	}
	return data
}

// putNoteBack leaves the note as an install that changed nothing found it.
func (in *Installer) putNoteBack(data []byte) {
	if data == nil {
		in.remove(unopenedName)
	} else if err := atomicfile.Write(in.path(copiesDir, unopenedName), data, 0o600); err != nil {
		in.say("could not write %s: %v", in.path(copiesDir, unopenedName), err)
	}
}

// openDatabase opens the database when that is owed to the Centurion of release
// m, which is installed, and returns what is to be said of it and of the runs.
// The note stays until it is done, so that running the update again tries again.
func (in *Installer) openDatabase(ctx context.Context, m release.Manifest) []string {
	data := in.note()
	if data == nil {
		return nil
	}
	var o unopened
	if json.Unmarshal(data, &o) != nil {
		return []string{fmt.Sprintf("%s cannot be read: see that the database is copied, then run 'lgs centurion db migrate' and remove the file", in.path(copiesDir, unopenedName))}
	}
	d, err := in.databases()
	if err != nil || o.Centurion != centurionOf(m, in.Platform) || !d.present() {
		in.remove(unopenedName)
		return nil
	}
	// A daemon of the new release has opened it.
	if served, _ := service.Locked(d.Lock + ".serve.lock"); served {
		in.remove(unopenedName)
		return nil
	}
	if !isFile(filepath.Join(o.Backup, metaName)) {
		in.remove(unopenedName)
		return []string{fmt.Sprintf("the copy of the database made before the update, %s, is not there, so lgs leaves the database as it is. Run 'lgs centurion db backup', then 'lgs centurion db migrate'", o.Backup)}
	}
	if err := reached("open"); err != nil {
		return nil
	}
	if out, err := in.installedCenturion(ctx, d, "db", "migrate"); err != nil {
		back := "'lgs update --release " + o.From.Release + "' goes back to it"
		if o.Kind != beforeUpdate {
			back = takingUp + " says how to use it"
		}
		return []string{
			fmt.Sprintf("release %s is installed, but its Centurion could not open the database: %v %s", m.Release, err, tool.Line(string(out), saidBytes)),
			fmt.Sprintf("its runs cannot be listed until it is open. Run 'lgs update' to try again. The database as it was is in %s; %s", o.Backup, back),
		}
	}
	in.remove(unopenedName)
	return in.waitingRuns(ctx, d)
}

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
	cmd.Env = append(in.centurionEnv(), "CENTURION_DATABASE="+d.Lock, "CENTURION_STORE="+d.Store)
	var errs strings.Builder
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		return []byte(errs.String()), err
	}
	return out, nil
}
