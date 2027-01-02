package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/rejoin"
	"github.com/locusipse/legatus/internal/service"
	"github.com/locusipse/legatus/internal/tool"
)

// How long Check waits for a tool's version and for the release source.
var (
	versionWait = 30 * time.Second
	sourceWait  = 30 * time.Second
)

// Report is what Check found.
type Report struct {
	Release  string   // the installed release, or ""
	Problems []string // what is broken; empty for a sound install
	// Unfinished means another lgs is in place than the tools' release, so the
	// launchers, workflow tables and grants were not checked.
	Unfinished bool
	// kept counts the problems that another 'lgs install' leaves in place.
	kept int
}

// Broken is the failure that sums up the problems of an installed release.
func (r Report) Broken() error {
	n := len(r.Problems)
	if n == r.kept {
		return fmt.Errorf("the install is broken (%d found)", n)
	}
	return fmt.Errorf("the install is broken (%d found); 'lgs install' writes it again", n)
}

// Check verifies the install and says whether another release is available.
// It changes nothing. An available release, and a source it cannot reach,
// are reported but are not problems.
func (in *Installer) Check(ctx context.Context) (Report, error) {
	unlock, err := in.sharedLock()
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	old, err := manifest.Read(in.Home)
	if err != nil {
		return Report{Problems: []string{err.Error()}}, nil
	}
	ahead := in.ahead(old)
	r := Report{Release: old.Release, Problems: in.verify(ctx, old, ahead), Unfinished: ahead}
	database, kept := in.databaseProblems(ctx, old)
	r.Problems, r.kept = append(r.Problems, database...), kept
	in.say("release %s is installed in %s", old.Release, in.Home)
	if ahead {
		in.say("an update or a going back did not finish: another lgs is in place, and the tools are still those of release %s. The launchers, workflow tables and grants were not checked, and no tool was run. 'lgs update' brings lgs and the tools to one release", old.Release)
	}
	in.available(ctx, old)
	return r, nil
}

// ahead says that bin/lgs was replaced and the tools were not: an update or a
// going back stopped between the two.
func (in *Installer) ahead(m manifest.Manifest) bool {
	have, err := fetch.SHA256(in.path("bin", Program))
	kept, errKept := fetch.SHA256(in.path("versions", m.Release, cachedName))
	return err == nil && errKept == nil && have == m.ProgramSHA256 && have != kept &&
		in.isCurrent(m.Release) && !isFile(in.path(journalName))
}

// sharedLock refuses to look while an install or uninstall is changing the
// home. It creates nothing.
func (in *Installer) sharedLock() (func(), error) {
	f, err := os.Open(in.path(".lock"))
	if errors.Is(err, fs.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w in %s", ErrLocked, in.Home)
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return func() { f.Close() }, nil
}

// verify returns what is wrong with the installed release. It runs a tool
// only when the tool's launcher and files are as installed. ahead leaves out what
// this lgs words otherwise than the one that installed the tools.
func (in *Installer) verify(ctx context.Context, m manifest.Manifest, ahead bool) []string {
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	for _, name := range ownFolders {
		if in.foreignFolder(name) {
			add("%s is a link or a file, not a folder lgs made", in.path(name))
		}
	}
	root := in.path("versions", m.Release)
	if t, err := os.Readlink(in.path("current")); err != nil || t != filepath.Join("versions", m.Release) {
		add("%s does not point at release %s", in.path("current"), m.Release)
	}
	if _, err := os.Stat(filepath.Join(root, completeName)); err != nil {
		add("release %s is not unpacked: %v", m.Release, err)
		return problems
	}
	files := verifyFiles(root)
	problems = append(problems, files...)
	var components []string
	for _, c := range m.Components {
		components = append(components, c.Name)
	}
	for _, name := range required(components) {
		if !isExecutable(filepath.Join(root, name)) {
			add("%s is not an executable", filepath.Join(root, name))
		}
	}

	intact := map[string]bool{}
	for _, c := range m.Components {
		for _, n := range c.Bin {
			p := in.path("bin", n)
			data, mode, ok := regular(p)
			switch {
			case !ok:
				add("%s is missing or is not a file", p)
			case mode&0o100 == 0 || !ahead && digest(data) != digest(launcher(in.Home, c.Name, n)):
				add("%s is not the launcher lgs wrote", p)
			case !ahead:
				intact[n] = true
			}
		}
	}
	if data, mode, ok := regular(in.path("bin", Program)); !ok || mode&0o100 == 0 || digest(data) != m.ProgramSHA256 {
		add("%s is missing or is not the installed lgs", in.path("bin", Program))
	}

	marks, err := readFiles(root)
	if err == nil {
		for _, c := range m.Components {
			for _, n := range c.Share {
				problems = append(problems, in.verifyShare(n, c.Name+"/share/"+n, marks)...)
			}
		}
	}
	for _, t := range home.Tools {
		if st, err := os.Stat(in.path(t.Name)); err != nil || !st.IsDir() {
			add("the %s home %s is missing", t.Name, in.path(t.Name))
		}
	}
	if len(files) > 0 || ahead {
		return problems
	}
	problems = append(problems, in.verifyFolders(ctx, m, intact["centurion"])...)
	for _, t := range home.Tools {
		if !intact[t.Name] {
			continue
		}
		out, err := version(ctx, in.path("bin", t.Name), t.VersionArgs)
		if err != nil {
			add("%s %s failed: %v", t.Name, strings.Join(t.VersionArgs, " "), err)
			continue
		}
		in.say("%s answers: %s", t.Name, out)
	}
	return problems
}

// verifyShare compares share/<name> with the release's files under prefix.
func (in *Installer) verifyShare(name, prefix string, marks map[string]string) []string {
	var problems []string
	dir := in.path("share", name)
	if st, err := os.Lstat(dir); err != nil || st.Mode()&fs.ModeSymlink != 0 {
		return []string{dir + " is missing or is a link"}
	}
	for rel, want := range marks {
		var p string
		if rel == prefix {
			p = dir
		} else if rest, ok := strings.CutPrefix(rel, prefix+"/"); ok {
			p = filepath.Join(dir, filepath.FromSlash(rest))
		} else {
			continue
		}
		if got, err := fileMark(p); err != nil || got != want {
			problems = append(problems, p+" differs from the release")
		}
	}
	return problems
}

func version(ctx context.Context, program string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return line, nil
}

// available says whether the source holds another release.
func (in *Installer) available(ctx context.Context, old manifest.Manifest) {
	ctx, cancel := context.WithTimeout(ctx, sourceWait)
	defer cancel()
	tmp, err := os.MkdirTemp("", "lgs-")
	if err != nil {
		in.say("could not check for another release: %v", err)
		return
	}
	defer os.RemoveAll(tmp)
	m, err := in.releaseManifest(ctx, tmp)
	switch {
	case err != nil:
		in.say("could not check for another release: %v", err)
	case m.Release == old.Release:
		in.say("release %s is up to date", old.Release)
	default:
		in.say("release %s is available (installed: %s); run lgs update", m.Release, old.Release)
		if assets, err := m.For(in.Platform); err == nil {
			in.reportComponents(old, m, assets)
		}
	}
}

// databaseProblems is what stands in the way of the installed Centurion using
// its database, and of it joining the further databases of a moved home.
func (in *Installer) databaseProblems(ctx context.Context, old manifest.Manifest) (problems []string, kept int) {
	problems, kept = in.configuredProblems(ctx, old)
	// What was not searched is not called sound.
	for _, said := range in.unsearched() {
		problems, kept = append(problems, said), kept+1
	}
	program, home := in.path("bin", "centurion"), in.path("centurion")
	configured, err := service.Database(home)
	if err != nil || len(in.Moved)+len(in.Found) == 0 || !rejoin.Offered(ctx, program, home) {
		return problems, kept
	}
	for _, database := range unique(slices.Concat(in.Moved, in.Found)) {
		if database == configured || !isFile(database) {
			continue
		}
		r, err := rejoin.Check(ctx, program, home, database)
		if errors.Is(err, rejoin.ErrNotEngine) {
			continue
		}
		if left, why := in.notTheMoves(database, r, err); left {
			// Said, and no problem of the setup.
			if why != "" {
				in.say("%s", why)
			}
			continue
		}
		switch {
		case err != nil:
			problems = append(problems, "could not ask whether Centurion's store belongs to "+database+": "+err.Error())
		default:
			said, unmended := in.joinProblem(r, database)
			problems, kept = append(problems, said...), kept+unmended
		}
	}
	return problems, kept
}

// configuredProblems is databaseProblems of the configured database.
func (in *Installer) configuredProblems(ctx context.Context, old manifest.Manifest) (problems []string, kept int) {
	d, err := in.databases()
	if err != nil || !d.present() {
		return nil, 0
	}
	if program, home := in.path("bin", "centurion"), in.path("centurion"); rejoin.Offered(ctx, program, home) {
		if database, err := service.Database(home); err == nil && isFile(database) {
			r, err := rejoin.Check(ctx, program, home, database)
			if problems, kept := in.joinProblem(r, database); err == nil && problems != nil {
				return problems, kept
			}
		}
	} else if line := in.storeElsewhere(ctx, d); line != "" {
		return []string{"Centurion's daemon cannot start: " + line + ". Runs can still be listed. 'lgs install' does not mend this"}, 1
	}
	_, c, u, err := in.tool(ctx, d, "", "")
	switch {
	case err != nil:
		return nil, 0
	case u != nil:
		return []string{"Centurion's database was being put back and that did not finish; run lgs install"}, 0
	case c.Version != versionUnknown && older(installedCenturionOf(old), c.Version):
		return []string{"Centurion's database was last used by Centurion " + c.Version + ", newer than the installed one: run 'lgs install --release " +
			old.Release + "' to put its backup back, or 'lgs update'"}, 0
	case c.Standing != standingDamaged && unapplied(in.installedCenturion(ctx, d, "--json", "db", "status")):
		return []string{"Centurion's database is not brought up to date, so its runs cannot be listed: run 'lgs update'"}, 0
	}
	return nil, 0
}

// storeElsewhere is what Centurion says of a store that belongs to another
// database, which no daemon starts on, or "". Only listing a run's gates says it
// without a daemon, so those of a run that is not there are asked for.
func (in *Installer) storeElsewhere(ctx context.Context, d databases) string {
	if !isFile(d.files()[1]) {
		return ""
	}
	out, _ := in.installedCenturion(ctx, d, "gate", "list", "00000000-0000-7000-8000-000000000000")
	for _, l := range strings.Split(string(out), "\n") {
		if at := strings.Index(l, "the store belongs to the engine database"); at >= 0 {
			return tool.Line(l[at:], saidBytes)
		}
	}
	return ""
}
