package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// formaWrote says that forma wrote its folder of workflows.
	formaWrote bool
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
// said, and leaves its workflows to be asked about. What Forma writes is copied
// into formaDir.
func (in *Installer) grantsOf(ctx context.Context, rel, previous string, ships map[string]bool, formaDir string) granted {
	of := granted{release: rel, previous: previous}
	legatus, forma := in.allowings()
	allow := func(a allowing, found map[string]folders.Digest, said map[string]bool) {
		for _, name := range a.own {
			d, ok := found[a.tool+"/"+name]
			if !ok || len(d.Missing) > 0 {
				if !said[name] {
					in.say("%s/%s cannot be read whole: it will ask before it uses a folder or a program", a.tool, name)
				}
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
			allow(legatus, found, nil)
		}
	}
	refused, wrote, err := in.formaCopy(ctx, formaDir)
	of.formaWrote = wrote
	var found map[string]folders.Digest
	if err == nil {
		found, err = in.digests(ctx, formaDir)
	}
	switch {
	case errors.Is(err, errNoSums):
		in.say("%v, so none of its workflows is allowed anything: they will ask before they use a folder or a program", err)
	case err != nil:
		unread(forma, err)
	default:
		allow(forma, found, refused)
	}
	return of
}

// errNoSums means a Forma that does not say what it wrote.
var errNoSums = errors.New("this Forma does not give the checksums of its workflows' files")

// formaCopy has the installed forma write its folder of workflows, and makes
// into, which must not be there, a folder of its own that holds them: each
// workflow only when its directory holds exactly the files forma names, with
// the bytes forma says it wrote. It returns the workflows it refused, and
// whether forma wrote its folder.
func (in *Installer) formaCopy(ctx context.Context, into string) (refused map[string]bool, wrote bool, err error) {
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
		return nil, false, fmt.Errorf("forma workflows: %w", err)
	}
	var answer struct {
		Path      string
		Workflows []struct {
			Name  string
			Files []struct{ Path, SHA256 string }
		}
	}
	if json.Unmarshal(out, &answer) != nil || !filepath.IsAbs(answer.Path) || len(answer.Workflows) == 0 {
		return nil, false, errors.New("forma workflows: unrecognized answer")
	}
	for _, w := range answer.Workflows {
		if len(w.Files) == 0 {
			return nil, true, errNoSums
		}
	}
	if err := os.Mkdir(into, 0o700); err != nil {
		return nil, true, err
	}
	declared := []byte(`{"schema_version": 1, "prefix": "forma"}`)
	if err := os.WriteFile(filepath.Join(into, folders.File), declared, 0o600); err != nil {
		return nil, true, err
	}
	refused = map[string]bool{}
	for _, w := range answer.Workflows {
		name, ok := strings.CutPrefix(w.Name, "forma/")
		if !ok || !plainName(name) {
			continue
		}
		dir := filepath.Join(answer.Path, name)
		entries, err := os.ReadDir(dir)
		files := map[string][]byte{}
		if err == nil && len(entries) == len(w.Files) {
			for _, f := range w.Files {
				if data, _, ok := regular(filepath.Join(dir, f.Path)); ok && plainName(f.Path) && digest(data) == f.SHA256 {
					files[f.Path] = data
				}
			}
		}
		if len(files) != len(entries) || len(files) == 0 {
			refused[name] = true
			in.say("%s is not as Forma says it wrote it; %s is not allowed anything", dir, w.Name)
			continue
		}
		if err := os.Mkdir(filepath.Join(into, name), 0o700); err != nil {
			return nil, true, err
		}
		for file, data := range files {
			if err := os.WriteFile(filepath.Join(into, name, file), data, 0o600); err != nil {
				return nil, true, err
			}
		}
	}
	return refused, true, nil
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
	// Nothing is allowed by what is read here, so the folder is read as it is.
	if written := in.path("forma", "workflows"); centurion && isFile(filepath.Join(written, folders.File)) {
		found, err := in.digests(ctx, written)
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

// keepsApprovals says whether the installed Centurion may hold approvals a
// person gave. One that answers and has no command to carry them over has none:
// every release before the approvals has such a Centurion. A failure says
// nothing of which it is, so the carry is tried and says what it cannot do.
func (in *Installer) keepsApprovals(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, in.path("bin", "centurion"), "grant", "carry", "--help")
	cmd.WaitDelay = time.Second
	cmd.Env = in.centurionEnv()
	out, err := cmd.Output()
	return err != nil || strings.Contains(string(out), "Usage: centurion grant carry ")
}

// formaBefore copies the workflows of the installed Forma into a folder under
// tmp, before an install of another release changes it, or returns "".
func (in *Installer) formaBefore(ctx context.Context, old manifest.Manifest, rel, tmp string) string {
	if old.Release == "" || old.Release == rel {
		return ""
	}
	dir := filepath.Join(tmp, "forma-before")
	if _, _, err := in.formaCopy(ctx, dir); err != nil {
		in.say("could not read the workflows of the installed Forma (%v): an approval you gave one of them will be asked again", err)
		return ""
	}
	return dir
}

// carry has Centurion add, for the workflows of release rel, what a person
// approved for the exact workflows of the same names of the release before.
// Only Centurion writes approvals a person gave. It is done once, when the
// release changes: a repeated install would bring back what a person removed.
func (in *Installer) carry(ctx context.Context, old manifest.Manifest, rel, formaBefore, formaNow string) {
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
	if formaBefore != "" {
		one(formaBefore, formaNow)
	}
}
