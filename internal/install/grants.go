package install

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

	"github.com/locusipse/legatus/internal/folders"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/release"
)

// The workflows an install allows to use a folder and a program without being
// asked about: those lgs starts itself, and those a forma command starts. A
// workflow one of them starts is covered by its entry.
var (
	legatusOwn = []string{"assess", "build", "catch-up", "onboard", "repair"}
	formaOwn   = []string{"extract", "queue", "intake"}
)

// An allowing is a tool whose workflows an install allows, the folder and the
// program they name.
type allowing struct {
	tool            string
	own             []string
	folder, program string
}

// allowings are what Legatus's and Forma's workflows name of this machine,
// written as they resolve, which is what Centurion compares.
func (in *Installer) allowings() (legatus, forma allowing) {
	home := resolved(in.Home)
	return allowing{release.Workflows, legatusOwn, resolved(filepath.Join(home, "work")), resolved(filepath.Join(home, "bin", Program))},
		allowing{"forma", formaOwn, resolved(filepath.Join(home, "forma")), resolved(filepath.Join(home, "bin", "forma"))}
}

// granted is what an install of release allows, and of which earlier grants it
// keeps.
type granted struct {
	release, previous string
	now               []folders.Grant
	// unread are the tools whose digests could not be read: what stands for
	// them stays.
	unread []string
}

// releaseOf is the release and the workflow that the label of a grant of lgs
// names, "lgs-<release> <workflow> <folder|program>".
func releaseOf(label string) (rel, workflow string) {
	f := strings.Fields(strings.TrimPrefix(label, "lgs-"))
	if len(f) != 3 {
		return "", ""
	}
	return f[0], f[1]
}

// keeps says whether a grant that stands is to stay: one of the release before,
// whose runs may still be open, or one that cannot be written anew.
func (of granted) keeps(g folders.Grant) bool {
	rel, workflow := releaseOf(g.Label)
	switch {
	case rel == "":
		return false
	case rel == of.release:
		tool, _, _ := strings.Cut(workflow, "/")
		return slices.Contains(of.unread, tool) ||
			slices.ContainsFunc(of.now, func(n folders.Grant) bool { return n.Kind == g.Kind && n.Label == g.Label })
	}
	return rel == of.previous
}

// digests asks this install's Centurion what a folder of workflows holds.
func (in *Installer) digests(ctx context.Context, folder string) (map[string]folders.Digest, error) {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, in.path("bin", "centurion"), "workflow", "digest", folder, "--json")
	cmd.WaitDelay = time.Second
	cmd.Env = in.centurionEnv()
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%w %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return nil, err
	}
	return folders.Digests(out)
}

// shipped is the folder of Legatus's workflows as release rel was unpacked,
// which is checked; share/ is what a person may have changed.
func (in *Installer) shipped(rel string) string {
	return in.path("versions", rel, release.Workflows, "share", folders.Share(release.Workflows))
}

// grantsOf is what an install of rel allows. A digest that cannot be read is
// said, and leaves its workflows to be asked about.
func (in *Installer) grantsOf(ctx context.Context, rel, previous string, ships map[string]bool) granted {
	of := granted{release: rel, previous: previous}
	legatus, forma := in.allowings()
	allow := func(a allowing, found map[string]folders.Digest) {
		for _, name := range a.own {
			d, ok := found[a.tool+"/"+name]
			if !ok || len(d.Missing) > 0 {
				in.say("%s/%s cannot be read whole: it will ask before it uses a folder or a program", a.tool, name)
				continue
			}
			of.now = append(of.now, folders.Allow(rel, d, a.folder, a.program)...)
		}
	}
	unread := func(a allowing, err error) {
		of.unread = append(of.unread, a.tool)
		in.say("cannot read the digests of the workflows of %s: %v; they will ask before they use a folder or a program", a.tool, err)
	}
	if ships[legatus.tool] {
		if found, err := in.digests(ctx, in.shipped(rel)); err != nil {
			unread(legatus, err)
		} else {
			allow(legatus, found)
		}
	}
	found, err := in.formaDigests(ctx)
	if err != nil {
		unread(forma, err)
	} else {
		allow(forma, found)
	}
	return of
}

// formaDigests has the installed forma write its folder of workflows and reads
// the digests of those it names.
func (in *Installer) formaDigests(ctx context.Context) (map[string]folders.Digest, error) {
	tmp, err := os.MkdirTemp("", "lgs-forma-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := in.formaCopy(ctx, tmp); err != nil {
		return nil, err
	}
	return in.digests(ctx, tmp)
}

// formaCopy has the installed forma write its folder of workflows, and copies
// into into what it says it wrote there.
func (in *Installer) formaCopy(ctx context.Context, into string) error {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, in.path("bin", "forma"), "workflows", "--json")
	cmd.WaitDelay = time.Second
	// The launcher says which home and which launcher, unless the caller's
	// environment does; these are this install's.
	for _, v := range in.centurionEnv() {
		if !strings.HasPrefix(v, "FORMA_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("forma workflows: %w", err)
	}
	var answer struct {
		Path      string
		Workflows []struct{ Name string }
	}
	if json.Unmarshal(out, &answer) != nil || !filepath.IsAbs(answer.Path) || len(answer.Workflows) == 0 {
		return errors.New("forma workflows: unrecognized answer")
	}
	names := []string{}
	for _, w := range answer.Workflows {
		if name, ok := strings.CutPrefix(w.Name, "forma/"); ok && plainName(name) {
			names = append(names, name)
		}
	}
	return in.copyWorkflows(answer.Path, into, names)
}

// copyWorkflows copies the named workflows of the folder from, each only when
// its directory holds exactly its manifest and entry file: a digest of anything
// more would allow what nobody wrote.
func (in *Installer) copyWorkflows(from, into string, names []string) error {
	copied := func(name string) error {
		data, _, ok := regular(filepath.Join(from, name))
		if !ok {
			return fmt.Errorf("%s is not a file", filepath.Join(from, name))
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(into, name)), 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(into, name), data, 0o600)
	}
	if err := copied(folders.File); err != nil {
		return err
	}
	for _, name := range names {
		dir := filepath.Join(from, name)
		var manifest struct{ Name, Entry string }
		data, _, ok := regular(filepath.Join(dir, "bundle.json"))
		entries, err := os.ReadDir(dir)
		if !ok || err != nil || json.Unmarshal(data, &manifest) != nil || manifest.Name != name ||
			!plainName(manifest.Entry) || len(entries) != 2 || slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
			return !e.Type().IsRegular() || e.Name() != "bundle.json" && e.Name() != manifest.Entry
		}) {
			in.say("%s holds other than the manifest and the entry file of %s; it is not allowed anything", dir, name)
			continue
		}
		for _, file := range []string{"bundle.json", manifest.Entry} {
			if err := copied(filepath.Join(name, file)); err != nil {
				return err
			}
		}
	}
	return nil
}

// verifyGrants returns what is wrong with the grants of lgs: one that is
// missing or of another form of a workflow, and one of a release that is not
// installed. It writes nothing.
func (in *Installer) verifyGrants(ctx context.Context, m manifest.Manifest, ships map[string]bool, text string, centurion bool) []string {
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	p := in.path("centurion", "config.toml")
	stand := folders.Grants(text)
	legatus, forma := in.allowings()
	expected := map[[2]string]bool{}
	verify := func(a allowing, found map[string]folders.Digest, err error) {
		if err != nil {
			add("cannot read the digests of the workflows of %s: %v", a.tool, err)
		}
		for _, name := range a.own {
			d, ok := found[a.tool+"/"+name]
			if err == nil && (!ok || len(d.Missing) > 0) {
				continue
			}
			d.Name = a.tool + "/" + name
			for _, want := range folders.Allow(m.Release, d, a.folder, a.program) {
				expected[[2]string{want.Kind, want.Label}] = true
				i := slices.IndexFunc(stand, func(g folders.Grant) bool { return g.Kind == want.Kind && g.Label == want.Label })
				switch {
				case i < 0:
					add("%s has no table [%s.%q]: %s will ask", p, want.Kind, want.Label, d.Name)
				case err == nil && stand[i] != want:
					add("[%s.%q] in %s is not what this release allows; run lgs install", want.Kind, want.Label, p)
				}
			}
		}
	}
	if centurion && ships[legatus.tool] {
		found, err := in.digests(ctx, in.shipped(m.Release))
		verify(legatus, found, err)
	}
	if written := in.path("forma", "workflows"); centurion && isFile(filepath.Join(written, folders.File)) {
		found, err := func() (map[string]folders.Digest, error) {
			tmp, err := os.MkdirTemp("", "lgs-forma-")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(tmp)
			entries, err := os.ReadDir(written)
			if err != nil {
				return nil, err
			}
			var names []string
			for _, e := range entries {
				if e.IsDir() && plainName(e.Name()) {
					names = append(names, e.Name())
				}
			}
			if err := in.copyWorkflows(written, tmp, names); err != nil {
				return nil, err
			}
			return in.digests(ctx, tmp)
		}()
		verify(forma, found, err)
	}
	for _, g := range stand {
		rel, _ := releaseOf(g.Label)
		if rel != m.PreviousRelease && !expected[[2]string{g.Kind, g.Label}] && centurion {
			add("[%s.%q] in %s is not of the installed release; run lgs install", g.Kind, g.Label, p)
		}
	}
	return problems
}

// formaBefore copies the workflows of the installed Forma into a folder under
// tmp, before an install of another release changes it, or returns "".
func (in *Installer) formaBefore(ctx context.Context, old manifest.Manifest, rel, tmp string) string {
	if old.Release == "" || old.Release == rel {
		return ""
	}
	dir := filepath.Join(tmp, "forma-before")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return ""
	}
	if err := in.formaCopy(ctx, dir); err != nil {
		in.say("could not read the workflows of the installed Forma (%v): an approval you gave one of them will be asked again", err)
		return ""
	}
	return dir
}

// carry has Centurion add, for the workflows of release rel, what a person
// approved for the exact workflows of the same names of the release before.
// Only Centurion writes approvals a person gave. It is done once, when the
// release changes: a repeated install would bring back what a person removed.
func (in *Installer) carry(ctx context.Context, old manifest.Manifest, rel, formaBefore, tmp string) {
	if old.Release == "" || old.Release == rel {
		return
	}
	one := func(from, to string) {
		if !isFile(filepath.Join(from, folders.File)) || !isFile(filepath.Join(to, folders.File)) {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, versionWait)
		defer cancel()
		cmd := exec.CommandContext(ctx, in.path("bin", "centurion"), "grant", "carry", "--from", from, "--to", to)
		cmd.WaitDelay = time.Second
		cmd.Env = in.centurionEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			in.say("could not carry your approvals over: %v %s; what was not carried is asked again", err, strings.TrimSpace(string(out)))
			return
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line != "" {
				in.say("%s", line)
			}
		}
	}
	one(in.shipped(old.Release), in.shipped(rel))
	if formaBefore == "" {
		return
	}
	now := filepath.Join(tmp, "forma-now")
	err := os.Mkdir(now, 0o700)
	if err == nil {
		err = in.formaCopy(ctx, now)
	}
	if err != nil {
		in.say("could not read the workflows of Forma (%v): an approval you gave one of them will be asked again", err)
		return
	}
	one(formaBefore, now)
}
