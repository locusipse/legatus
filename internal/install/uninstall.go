package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/manifest"
)

// Uninstall removes lgs, the launchers, the share/ entries, versions/,
// current and manifest.json. It keeps each tool's home, with its data and
// settings, and any file it did not write.
func (in *Installer) Uninstall(ctx context.Context) error {
	if _, err := manifest.Read(in.Home); err != nil {
		return err
	}
	unlock, err := in.lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := manifest.Read(in.Home)
	if err != nil {
		return err
	}
	j, err := in.readJournal()
	if err != nil {
		return err
	}
	in.stopDaemon(ctx)
	// Which release opened the databases is kept with them: the next install
	// copies them, or takes a copy, by it.
	if d, err := in.databases(); err == nil && d.present() {
		if last, ok := installed(old); ok {
			if err := in.writeJSON(openerName, last); err != nil {
				in.say("could not write down which release used Centurion's database, so the next install copies it: %v", err)
			}
		}
	}
	if _, err := in.listFolders(nil, granted{}); err != nil {
		return err
	}

	remove := func(name string, ours func(sum string) bool) error {
		p := in.path("bin", name)
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if data, _, ok := regular(p); !ok || !ours(digest(data)) {
			in.say("left %s, which lgs did not write", p)
			return nil
		}
		return os.Remove(p)
	}
	launchers := map[string]bool{}
	for n := range old.Launchers {
		launchers[n] = true
	}
	for n := range j.Launchers {
		launchers[n] = true
	}
	for _, n := range sortedKeys(launchers) {
		if !plainName(n) {
			return fmt.Errorf("manifest.json names a bad launcher: %s", n)
		}
		if err := remove(n, func(sum string) bool { return j.ourLauncher(n, sum, old) }); err != nil {
			return err
		}
	}
	if err := remove(Program, func(sum string) bool { return j.ourProgram(sum, old) }); err != nil {
		return err
	}
	shares := listedShares(old)
	for _, n := range sortedKeys(j.Shares) {
		if slices.Contains(shares, n) {
			continue
		}
		p := in.path("share", n)
		if _, err := os.Lstat(p); err == nil && !j.ourShare(n, p) {
			in.say("left %s, which lgs did not write", p)
			continue
		}
		shares = append(shares, n)
	}
	if in.foreignFolder("share") {
		in.say("left %s, which is not a folder lgs made", in.path("share"))
		shares = nil
	}
	for _, n := range shares {
		for _, p := range []string{n, "." + n + ".new", "." + n + ".old"} {
			if err := os.RemoveAll(in.path("share", p)); err != nil {
				return fmt.Errorf("remove share/%s: %w", p, err)
			}
		}
	}
	if st, err := os.Lstat(in.path("current")); err == nil && st.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(in.path("current")); err != nil {
			return err
		}
	}
	// versions/ goes before manifest.json, so a failed removal can be run
	// again.
	if err := os.RemoveAll(in.path("versions")); err != nil {
		return fmt.Errorf("remove %s: %w", in.path("versions"), err)
	}
	if err := ignoreMissing(os.Remove(in.path(olderName))); err != nil {
		return err
	}
	if err := os.Remove(in.path(journalName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(in.path(manifest.Name)); err != nil {
		return err
	}
	if err := in.cleanPartial(slices.Collect(maps.Keys(launchers))); err != nil {
		return err
	}
	// Viewers still running keep running and stop when idle; only their
	// sockets are here.
	if err := os.RemoveAll(in.path("run")); err != nil {
		return err
	}
	// Which run does which work; Centurion keeps the runs.
	if err := os.RemoveAll(in.path("work")); err != nil {
		return err
	}
	os.Remove(in.path("bin")) // only if empty
	if !in.foreignFolder("share") {
		os.Remove(in.path("share")) // only if empty
	}
	os.Remove(in.path(".lock"))
	if all, _ := in.copies(); len(all) > 0 {
		in.say("kept what %s holds of Centurion's database; remove it yourself when you need none", in.path(copiesDir))
	}
	in.say("removed the programs from %s; kept the data and settings", in.Home)
	return nil
}

// centurionEnv is the environment that names this install's Centurion home,
// whatever CENTURION_ variables the caller has.
func (in *Installer) centurionEnv() []string {
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CENTURION_") {
			env = append(env, v)
		}
	}
	return append(env, "CENTURION_HOME="+in.path("centurion"))
}

// stopDaemon asks this install's centuriond to stop, so that it is not left
// running from programs about to be removed. It names this install's home,
// whatever CENTURION_HOME and CENTURION_DATABASE say, so it cannot reach
// another one. Its failure changes nothing.
func (in *Installer) stopDaemon(ctx context.Context) {
	cli := in.path("current", "centurion", "bin", "centurion")
	if !isExecutable(cli) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "serve", "stop")
	cmd.WaitDelay = time.Second
	cmd.Env = in.centurionEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		in.say("centurion serve stop: %v %s", err, strings.TrimSpace(string(out)))
	}
}
