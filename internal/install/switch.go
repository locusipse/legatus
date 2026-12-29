package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
)

// plan is what one release puts in the home.
type plan struct {
	bins      map[string][]string // programs, by component
	shares    map[string][]string // share/ entries, by component
	launchers map[string][]byte   // bin/ name to content
	// owned are the share/ entries that exist and are the installer's.
	owned map[string]bool
	// known are the share/ names whose .<name>.new and .<name>.old are the
	// installer's: those shipped or listed in manifest.json.
	known    map[string]bool
	shareDir string
	// hadShare says whether share/ existed before this run.
	hadShare bool
	// folders are the tools whose share/ entry holds a folder of workflows.
	folders map[string]bool
	// journal is what killed runs left, and program the checksum of the lgs
	// this run puts in bin/.
	journal journal
	program string
}

// plan lists each component's programs and share/ entries under root and
// refuses a clash: a component that ships lgs, one name in two components,
// or an entry in bin/ or share/ that the installer did not create.
func (in *Installer) plan(root string, assets []release.Asset, old manifest.Manifest, program string) (*plan, error) {
	n := &plan{
		bins: map[string][]string{}, shares: map[string][]string{}, launchers: map[string][]byte{},
		owned: map[string]bool{}, known: map[string]bool{}, shareDir: in.path("share"),
		folders: map[string]bool{},
	}
	j, err := in.readJournal()
	if err != nil {
		return nil, err
	}
	n.journal = j
	for _, name := range listedShares(old) {
		n.known[name] = true
		if _, err := os.Lstat(in.path("share", name)); err == nil {
			n.owned[name] = true
		}
	}
	for name := range j.Shares {
		n.known[name] = true
		if j.ourShare(name, in.path("share", name)) {
			n.owned[name] = true
		}
	}
	shareOwner := map[string]string{}
	binOwner := map[string]string{}
	for _, a := range assets {
		dir := filepath.Join(root, a.Component, "bin")
		entries, err := os.ReadDir(dir)
		if a.Component == release.Workflows && errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				continue // a dangling link is not a program
			}
			if name == Program {
				return nil, fmt.Errorf("%s ships a program named %s", a.Component, Program)
			}
			if other, ok := binOwner[name]; ok {
				return nil, fmt.Errorf("two components ship a program named %s: %s and %s", name, other, a.Component)
			}
			binOwner[name] = a.Component
			n.bins[a.Component] = append(n.bins[a.Component], name)
			n.launchers[name] = launcher(in.Home, a.Component, name)
			if err := in.checkSlot(name, n.launchers[name], old, j); err != nil {
				return nil, err
			}
		}
		sdir := filepath.Join(root, a.Component, "share")
		entries, err = os.ReadDir(sdir)
		if errors.Is(err, fs.ErrNotExist) {
			continue // share/ is optional
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", sdir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if other, ok := shareOwner[name]; ok {
				return nil, fmt.Errorf("two components ship a share entry named %s: %s and %s", name, other, a.Component)
			}
			shareOwner[name] = a.Component
			n.shares[a.Component] = append(n.shares[a.Component], name)
			n.known[name] = true
			if slices.Contains(folders.Tools, name) && isFile(filepath.Join(sdir, folders.Share(name), folders.File)) {
				n.folders[name] = true
			}
			if p := in.path("share", name); !n.owned[name] {
				if _, err := os.Lstat(p); err == nil {
					return nil, fmt.Errorf("%s exists and was not installed here", p)
				}
			}
		}
	}
	for _, t := range home.Tools {
		if st, err := os.Stat(in.path(t.Name)); err == nil && !st.IsDir() {
			return nil, fmt.Errorf("%s exists and is not a directory", in.path(t.Name))
		}
	}
	if st, err := os.Lstat(in.path("current")); err == nil && st.Mode()&fs.ModeSymlink == 0 {
		return nil, fmt.Errorf("%s is not a link; refusing to replace it", in.path("current"))
	}
	sum, err := fetch.SHA256(program)
	if err != nil {
		return nil, err
	}
	if err := in.checkProgramSlot(old, j, sum); err != nil {
		return nil, err
	}
	n.program = sum
	return n, nil
}

// checkSlot refuses an existing bin/ entry that is neither a launcher
// recorded in manifest.json or the journal nor the one about to be written.
func (in *Installer) checkSlot(name string, content []byte, old manifest.Manifest, j journal) error {
	p := in.path("bin", name)
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if data, _, ok := regular(p); ok {
		if d := digest(data); j.ourLauncher(name, d, old) || d == digest(content) {
			return nil
		}
	}
	return fmt.Errorf("%s exists and was not installed here", p)
}

// checkProgramSlot refuses a bin/lgs that is neither one recorded in
// manifest.json or the journal nor the one about to be written.
func (in *Installer) checkProgramSlot(old manifest.Manifest, j journal, sum string) error {
	p := in.path("bin", Program)
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if data, _, ok := regular(p); ok {
		if d := digest(data); j.ourProgram(d, old) || d == sum {
			return nil
		}
	}
	return fmt.Errorf("%s exists and was not installed here", p)
}

type saved struct {
	data []byte
	mode fs.FileMode
}

// switchTo moves current, the launchers, the share/ entries, lgs and
// manifest.json to the release, and puts all of it back if any step fails.
// manifest.json is written last. Each share/ entry of the installer's is
// renamed to .<name>.old and each staged .<name>.new to <name>; the .old
// entries are removed once the whole switch has succeeded. It returns the
// release kept as the previous one.
func (in *Installer) switchTo(ctx context.Context, m release.Manifest, assets []release.Asset, p *plan, old manifest.Manifest, program, tmp string) (string, error) {
	rel := m.Release
	cur := in.path("current")
	oldTarget, _ := os.Readlink(cur)
	// The release before is the one manifest.json names: current may already
	// name this one, left by a killed run.
	previous := old.PreviousRelease
	switch {
	case old.Release != "" && old.Release != rel:
		previous = old.Release
	case old.Release == "" && oldTarget != "" && filepath.Base(oldTarget) != rel:
		previous = filepath.Base(oldTarget)
	}
	// abort ends a switch that has changed nothing installed.
	// dropBin removes a bin/ this run made, if it is empty. One that was there,
	// such as a link of the person's, stays.
	_, binErr := os.Lstat(in.path("bin"))
	dropBin := func() {
		if errors.Is(binErr, fs.ErrNotExist) {
			os.Remove(in.path("bin")) // only if empty
		}
	}
	abort := func(err error) (string, error) {
		p.dropStagedShares()
		dropBin()
		return "", err
	}
	journalBefore, jErr := os.ReadFile(in.path(journalName))
	if jErr != nil && !errors.Is(jErr, fs.ErrNotExist) {
		return abort(jErr)
	}
	if err := os.MkdirAll(in.path("bin"), 0o755); err != nil {
		return abort(err)
	}

	// The launchers to restore: the ones that are there and are ours.
	before := map[string]saved{}
	names := map[string]bool{}
	for name := range old.Launchers {
		names[name] = true
	}
	for name := range p.launchers {
		names[name] = true
	}
	for name := range p.journal.Launchers {
		if plainName(name) {
			names[name] = true
		}
	}
	for name := range names {
		if data, mode, ok := regular(in.path("bin", name)); ok {
			if d := digest(data); p.journal.ourLauncher(name, d, old) || d == digest(p.launchers[name]) {
				before[name] = saved{data, mode}
			}
		}
	}
	dst := in.path("bin", Program)
	backup := filepath.Join(tmp, "old-lgs")
	hadProgram := false
	if _, mode, ok := regular(dst); ok {
		if err := atomicfile.Copy(dst, backup, mode); err != nil {
			return abort(err)
		}
		hadProgram = true
	}
	oldManifest, mErr := os.ReadFile(in.path(manifest.Name))
	hadManifest := mErr == nil

	// written are the launchers this run wrote; aside the share/ entries
	// moved to .<name>.old, placed those moved from .<name>.new to <name>.
	var written, aside, placed []string
	programWritten := false
	// config puts Centurion's config.toml back, once its tables are written.
	config := func() error { return nil }

	rollback := func(cause error) (string, error) {
		errs := []error{cause}
		// Before an import is undone, which moves the Centurion home.
		errs = append(errs, config())
		if in.Import != nil {
			errs = append(errs, in.Import.Undo())
		}
		for _, n := range written {
			if _, had := before[n]; !had {
				errs = append(errs, ignoreMissing(os.Remove(in.path("bin", n))))
			}
		}
		for n, s := range before {
			errs = append(errs, atomicfile.Write(in.path("bin", n), s.data, s.mode))
		}
		if programWritten {
			if hadProgram {
				errs = append(errs, atomicfile.Copy(backup, dst, 0o755))
			} else {
				errs = append(errs, ignoreMissing(os.Remove(dst)))
			}
		}
		for _, n := range placed {
			errs = append(errs, os.RemoveAll(filepath.Join(p.shareDir, n)))
		}
		for _, n := range aside {
			errs = append(errs, os.Rename(filepath.Join(p.shareDir, "."+n+".old"), filepath.Join(p.shareDir, n)))
		}
		p.dropStagedShares()
		if oldTarget == "" {
			errs = append(errs, ignoreMissing(os.Remove(cur)))
		} else {
			errs = append(errs, atomicfile.Symlink(oldTarget, cur))
		}
		if hadManifest {
			errs = append(errs, atomicfile.Write(in.path(manifest.Name), oldManifest, 0o644))
		} else {
			errs = append(errs, ignoreMissing(os.Remove(in.path(manifest.Name))))
			dropBin()
		}
		// What an earlier killed run left is still to be taken over.
		if jErr == nil {
			errs = append(errs, atomicfile.Write(in.path(journalName), journalBefore, 0o644))
		} else {
			errs = append(errs, os.Remove(in.path(journalName)))
		}
		in.say("the install failed; put back the installation as it was")
		return "", errors.Join(errs...)
	}

	// The journal is on disk before anything moves. From here on every
	// failure goes through rollback.
	j, err := p.journal.with(p, p.program)
	if err != nil {
		return abort(err)
	}
	if c := centurionOf(m, in.Platform); !slices.Contains(j.Centurions, c) {
		j.Centurions = append(j.Centurions, c)
	}
	if err := in.writeJournal(j); err != nil {
		return abort(err)
	}
	if err := reached("journal"); err != nil {
		return rollback(err)
	}
	if err := atomicfile.Symlink(filepath.Join("versions", rel), cur); err != nil {
		return rollback(err)
	}
	if err := reached("current"); err != nil {
		return rollback(err)
	}
	for _, n := range sortedKeys(before) {
		if _, ships := p.launchers[n]; !ships {
			if err := os.Remove(in.path("bin", n)); err != nil {
				return rollback(err)
			}
		}
	}
	for _, n := range sortedKeys(p.launchers) {
		if err := atomicfile.Write(in.path("bin", n), p.launchers[n], 0o755); err != nil {
			return rollback(err)
		}
		written = append(written, n)
	}
	if err := reached("launchers"); err != nil {
		return rollback(err)
	}
	for _, n := range sortedKeys(p.owned) {
		if err := os.Rename(filepath.Join(p.shareDir, n), filepath.Join(p.shareDir, "."+n+".old")); err != nil {
			return rollback(fmt.Errorf("move share/%s aside: %w", n, err))
		}
		aside = append(aside, n)
	}
	if err := reached("aside"); err != nil {
		return rollback(err)
	}
	var comps []manifest.Component
	for _, a := range assets {
		for _, n := range p.shares[a.Component] {
			if err := os.Rename(filepath.Join(p.shareDir, "."+n+".new"), filepath.Join(p.shareDir, n)); err != nil {
				return rollback(fmt.Errorf("move share/%s into place: %w", n, err))
			}
			placed = append(placed, n)
		}
		comps = append(comps, manifest.Component{
			Name: a.Component, Version: a.Version, Repo: a.Repo, Tag: a.Tag,
			File: a.File, SHA256: a.SHA256, Bin: p.bins[a.Component],
			Share: p.shares[a.Component],
		})
	}
	if err := reached("shares"); err != nil {
		return rollback(err)
	}
	if in.Import != nil {
		if err := in.Import.Commit(); err != nil {
			return rollback(err)
		}
	}
	if err := reached("import"); err != nil {
		return rollback(err)
	}
	if err := in.makeHomes(); err != nil {
		return rollback(err)
	}
	if err := reached("homes"); err != nil {
		return rollback(err)
	}
	of := in.grantsOf(ctx, rel, previous, p.folders, filepath.Join(tmp, formaNow))
	if config, err = in.listFolders(p.folders, of); err != nil {
		return rollback(err)
	}
	if err := reached("folders"); err != nil {
		return rollback(err)
	}
	if !sameContent(program, dst) {
		if err := atomicfile.Copy(program, dst, 0o755); err != nil {
			return rollback(err)
		}
		programWritten = true
	}
	if err := reached("program"); err != nil {
		return rollback(err)
	}
	launchers := map[string]string{}
	for n, content := range p.launchers {
		launchers[n] = digest(content)
	}
	now := time.Now
	if in.Now != nil {
		now = in.Now
	}
	err = manifest.Write(in.Home, manifest.Manifest{
		Home: in.Home, Release: rel, PreviousRelease: previous, Platform: in.Platform,
		Source: in.Source.String(), InstalledAt: now().UTC().Format("2006-01-02T15:04:05Z"),
		ProgramSHA256: p.program, FormaExplorer: m.FormaExplorer, Components: comps, Launchers: launchers,
	})
	if err != nil {
		return rollback(err)
	}
	if err := reached("manifest"); err != nil {
		return rollback(err)
	}
	if err := os.Remove(in.path(journalName)); err != nil {
		in.say("could not remove %s: %v", journalName, err)
	}
	for _, n := range aside {
		if err := os.RemoveAll(filepath.Join(p.shareDir, "."+n+".old")); err != nil {
			in.say("could not remove share/.%s.old: %v", n, err)
		}
	}
	return previous, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// listedShares is the share/ names manifest.json lists, leaving out any that
// is not a plain name.
func listedShares(m manifest.Manifest) []string {
	var out []string
	for _, c := range m.Components {
		for _, n := range c.Share {
			if plainName(n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
