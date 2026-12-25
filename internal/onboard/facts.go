package onboard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/locusipse/legatus/internal/tool"
)

// The bounds of what is read of one repository, and of one run.
const (
	maxManifests = 100
	maxManifest  = 512 << 10
	maxReadme    = 600
	readers      = 8
	// maxRepositories is how many repositories one run takes into projects.
	// Those past it are taken by the next one.
	maxRepositories = 300
	// maxPaths bounds the bytes of their paths together, so that they alone
	// cannot fill a model turn.
	maxPaths = 40_000
)

// Project is a project forma already has.
type Project struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Folder       string `json:"folder"`
	Repositories []struct {
		Name   string `json:"name"`
		Remote string `json:"remote"`
		Path   string `json:"path"`
	} `json:"repositories"`
}

// Repository is what one repository states.
type Repository struct {
	Path      string // relative to the folder, with slashes: its name here
	Dir       string
	Remote    string
	Revision  string // "" when it has no commit
	Date      string
	Files     int
	Bytes     int64
	Languages []string
	Readme    string
	Held      *Project // the project it is in, or nil

	stated stated
	// The build files that are not read: over maxManifest, past maxManifests,
	// and those that cannot be parsed.
	large, past, broken []string
}

// Dependency is one repository that a build file of another says it needs.
type Dependency struct {
	From string `json:"from"`
	To   string `json:"to"`
	File string `json:"file"` // in From
}

// Facts is what the repositories of a folder state.
type Facts struct {
	Folder       string
	Repositories []*Repository
	Dependencies []Dependency
	Projects     []Project // every project forma has
	Skipped      []string
}

// Repository returns the one at the path, or nil.
func (f *Facts) Repository(path string) *Repository {
	for _, r := range f.Repositories {
		if r.Path == path {
			return r
		}
	}
	return nil
}

// New are the repositories that are in no project and that this run takes,
// and how many more wait for another.
func (f *Facts) New() ([]*Repository, int) {
	var out []*Repository
	for _, r := range f.Repositories {
		if r.Held == nil {
			out = append(out, r)
		}
	}
	take, size := 0, 0
	for take < min(len(out), maxRepositories) {
		if size += len(out[take].Path); size > maxPaths {
			break
		}
		take++
	}
	return out[:take], len(out) - take
}

// Digest names what a proposal is checked against: the repositories, which of
// them are in a project, and what needs what. A new commit does not change it.
func (f *Facts) Digest() string {
	var repos [][2]string
	for _, r := range f.Repositories {
		held := ""
		if r.Held != nil {
			held = r.Held.ID
		}
		repos = append(repos, [2]string{r.Path, held})
	}
	return tool.Digest([]any{f.Folder, repos, f.Dependencies})
}

// Read reads the facts of the repositories below folder, which has its links
// resolved.
func Read(ctx context.Context, folder string, projects []Project) (*Facts, error) {
	found, err := Find(ctx, folder)
	if err != nil {
		return nil, err
	}
	f := &Facts{Folder: folder, Projects: projects, Skipped: found.Skipped}
	repos := make([]*Repository, len(found.Repositories))
	errs := make([]error, len(found.Repositories))
	var wait sync.WaitGroup
	slot := make(chan struct{}, readers)
	for i, rel := range found.Repositories {
		wait.Add(1)
		slot <- struct{}{}
		go func() {
			defer func() { <-slot; wait.Done() }()
			repos[i], errs[i] = readRepository(ctx, folder, rel)
		}()
	}
	wait.Wait()
	remotes := map[string]string{}
	unread := map[string][]string{}
	for i, r := range repos {
		if errs[i] != nil {
			unread["could not be read"] = append(unread["could not be read"], found.Repositories[i])
			continue
		}
		r.Held = holder(projects, r)
		// A project holds one clone of a remote.
		if key := remoteKey(r.Remote); key != "" && r.Held == nil {
			if first, ok := remotes[key]; ok {
				why := "a second clone of " + tool.Quoted(first)
				unread[why] = append(unread[why], r.Path)
				continue
			}
			remotes[key] = r.Path
		}
		f.Repositories = append(f.Repositories, r)
		for why, files := range map[string][]string{
			fmt.Sprintf("build files over %d KB, which are not read", maxManifest>>10):                     r.large,
			fmt.Sprintf("build files past the first %d of a repository, which are not read", maxManifests): r.past,
			"build files that cannot be parsed":                                                            r.broken,
		} {
			for _, file := range files {
				unread[why] = append(unread[why], r.Path+"/"+file)
			}
		}
	}
	f.Skipped = append(f.Skipped, sayAll(unread)...)
	f.depend()
	return f, ctx.Err()
}

// holder is the project that has the repository: by its folder on this
// machine, else by its remote.
func holder(projects []Project, r *Repository) *Project {
	mine, err := os.Stat(r.Dir)
	if err != nil {
		return nil
	}
	key := remoteKey(r.Remote)
	var byRemote *Project
	for i, p := range projects {
		for _, have := range p.Repositories {
			if st, err := os.Stat(have.Path); have.Path != "" && err == nil && os.SameFile(st, mine) {
				return &projects[i]
			}
			if key != "" && remoteKey(have.Remote) == key {
				byRemote = &projects[i]
			}
		}
	}
	return byRemote
}

var languages = map[string]string{
	".go": "go", ".c": "c", ".h": "c", ".cc": "c++", ".cpp": "c++", ".cxx": "c++", ".hpp": "c++", ".cppm": "c++",
	".ts": "typescript", ".tsx": "typescript", ".js": "javascript", ".jsx": "javascript", ".mjs": "javascript",
	".py": "python", ".rs": "rust", ".swift": "swift", ".java": "java", ".kt": "kotlin", ".rb": "ruby",
	".zig": "zig", ".lua": "lua", ".sh": "shell", ".sql": "sql", ".cs": "c#", ".php": "php",
}

var readmes = []string{"README.md", "README", "README.txt", "README.rst", "Readme.md", "readme.md"}

type blob struct{ path, id string }

func readRepository(ctx context.Context, folder, rel string) (*Repository, error) {
	r := &Repository{Path: rel, Dir: filepath.Join(folder, filepath.FromSlash(rel)), Languages: []string{}}
	if out, err := tool.GitRead(ctx, r.Dir, nil, "config", "--get", "remote.origin.url"); err == nil {
		r.Remote = strings.TrimSpace(string(out))
	}
	out, err := tool.GitRead(ctx, r.Dir, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return r, nil // no commit
	}
	r.Revision = strings.TrimSpace(string(out))
	if out, err = tool.GitRead(ctx, r.Dir, nil, "log", "-1", "--format=%cs", r.Revision); err != nil {
		return nil, err
	}
	r.Date = strings.TrimSpace(string(out))
	tree, err := tool.GitRead(ctx, r.Dir, nil, "ls-tree", "-r", "-z", "--long", "--full-tree", r.Revision)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	var wanted []blob
	manifests := 0
	for _, entry := range strings.Split(string(tree), "\x00") {
		meta, file, ok := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 || f[1] != "blob" || f[0] == "120000" {
			continue
		}
		parts := strings.Split(file, "/")
		if slices.ContainsFunc(parts[:len(parts)-1], func(s string) bool { return slices.Contains(vendored, s) || strings.HasPrefix(s, ".") }) {
			continue
		}
		size, _ := strconv.ParseInt(f[3], 10, 64)
		r.Files++
		r.Bytes += size
		if l := languages[path.Ext(file)]; l != "" {
			counts[l]++
		}
		switch {
		case slices.Contains(readmes, file):
			if size <= maxManifest {
				wanted = append(wanted, blob{file, f[2]})
			}
		case !isManifest(file):
		case size > maxManifest:
			r.large = append(r.large, file)
		case manifests == maxManifests:
			r.past = append(r.past, file)
		default:
			manifests++
			wanted = append(wanted, blob{file, f[2]})
		}
	}
	for l := range counts {
		r.Languages = append(r.Languages, l)
	}
	sort.Slice(r.Languages, func(i, j int) bool {
		a, b := r.Languages[i], r.Languages[j]
		return counts[a] > counts[b] || counts[a] == counts[b] && a < b
	})
	r.Languages = r.Languages[:min(len(r.Languages), 3)]
	return r, r.blobs(ctx, wanted)
}

// blobs reads the files with one git, which applies no filter to them.
func (r *Repository) blobs(ctx context.Context, list []blob) error {
	if len(list) == 0 {
		return nil
	}
	var in strings.Builder
	for _, b := range list {
		in.WriteString(b.id + "\n")
	}
	out, err := tool.GitRead(ctx, r.Dir, []byte(in.String()), "cat-file", "--batch")
	if err != nil {
		return err
	}
	rd := bufio.NewReader(bytes.NewReader(out))
	for _, b := range list {
		head, err := rd.ReadString('\n')
		if err != nil {
			return err
		}
		f := strings.Fields(head)
		if len(f) != 3 {
			return errors.New("a file cannot be read")
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			return err
		}
		content := make([]byte, n+1) // and the line end after it
		if _, err := io.ReadFull(rd, content); err != nil {
			return err
		}
		if slices.Contains(readmes, b.path) {
			r.Readme = tool.Line(string(content[:n]), maxReadme)
		} else if !r.stated.parse(b.path, content[:n]) {
			r.broken = append(r.broken, b.path)
		}
	}
	return nil
}

// depend matches what each repository needs to the others. What is outside
// the folder is no dependency here. A name that two repositories have links
// nothing, and is said.
func (f *Facts) depend() {
	named := map[[2]string][]string{}
	// Remotes as they are, and in one letter case: "" where two share that.
	remotes, folded := map[string]string{}, map[string]string{}
	for _, r := range f.Repositories {
		for _, n := range r.stated.names {
			k := [2]string{n.eco, n.name}
			if !slices.Contains(named[k], r.Path) {
				named[k] = append(named[k], r.Path)
			}
		}
		if k := remoteKey(r.Remote); k != "" {
			remotes[k] = r.Path
			low := strings.ToLower(k)
			if _, two := folded[low]; two {
				folded[low] = ""
			} else {
				folded[low] = r.Path
			}
		}
	}
	byRemote := func(key string) string {
		if at, ok := remotes[key]; ok {
			return at
		}
		return folded[strings.ToLower(key)]
	}
	containing := func(dir string) string {
		for _, r := range f.Repositories {
			if dir != r.Dir && !strings.HasPrefix(dir, r.Dir+string(filepath.Separator)) {
				continue
			}
			// What is in a repository inside it is not its own.
			for d := dir; d != r.Dir; d = filepath.Dir(d) {
				if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
					return ""
				}
			}
			return r.Path
		}
		return ""
	}
	shared := map[string][]string{}
	byName := func(from, eco, name string) string {
		for {
			if at := named[[2]string{eco, name}]; len(at) > 0 {
				if len(at) == 1 {
					return at[0]
				}
				if !slices.Contains(at, from) {
					shared[sharedName] = append(shared[sharedName], from+" needs "+name)
				}
				return ""
			}
			// A Go requirement may name a package below a module's path.
			cut := strings.LastIndex(name, "/")
			if eco != ecoGo || cut < 0 {
				return ""
			}
			name = name[:cut]
		}
	}
	// A clone by a path of this machine, which may be written with ".git".
	byFolder := func(dir string) string {
		// Only to compare: the folder has its links resolved.
		if to, err := filepath.EvalSymlinks(dir); err == nil {
			dir = to
		}
		if at := containing(filepath.Clean(dir)); at != "" {
			return at
		}
		return containing(strings.TrimSuffix(filepath.Clean(dir), ".git"))
	}
	seen := map[[2]string]bool{}
	for _, r := range f.Repositories {
		for _, n := range r.stated.needs {
			to := ""
			switch {
			case n.path != "":
				to = containing(filepath.Join(r.Dir, filepath.FromSlash(n.path)))
			case strings.HasPrefix(n.url, "./") || strings.HasPrefix(n.url, "../"):
				// A submodule's URL may be relative to the repository's own.
				if k := remoteKey(r.Remote); k != "" {
					to = byRemote(strings.TrimSuffix(path.Join(k, n.url), ".git"))
				} else {
					to = byFolder(filepath.Join(r.Dir, filepath.FromSlash(n.url)))
				}
			case n.url != "":
				if k := remoteKey(n.url); k != "" {
					if to = byRemote(k); to == "" {
						to = byRemote(archived(k))
					}
					// An archive's address may be a mirror's: the name
					// beside it still tells. A Git repository's tells only of
					// one that has no remote to match.
					if to == "" && n.name != "" {
						to = byName(r.Path, n.eco, n.name)
						if gitAddress(n.url) && to != "" && remoteKey(f.Repository(to).Remote) != "" {
							to = ""
						}
					}
				} else if dir := localPath(n.url); dir != "" {
					to = byFolder(dir)
				}
			default:
				to = byName(r.Path, n.eco, n.name)
			}
			if to != "" && to != r.Path && !seen[[2]string{r.Path, to}] {
				seen[[2]string{r.Path, to}] = true
				f.Dependencies = append(f.Dependencies, Dependency{From: r.Path, To: to, File: n.file})
			}
		}
	}
	f.Skipped = append(f.Skipped, sayAll(shared)...)
	sort.Slice(f.Dependencies, func(i, j int) bool {
		a, b := f.Dependencies[i], f.Dependencies[j]
		return a.From < b.From || a.From == b.From && a.To < b.To
	})
}

const sharedName = "dependencies on a package name that several repositories have, which link nothing"

// gitAddress reports whether a URL is one of a Git repository, and not of an
// archive.
func gitAddress(address string) bool {
	address, _, _ = strings.Cut(address, "#")
	return strings.HasPrefix(address, "git") || strings.HasPrefix(address, "ssh:") || strings.HasSuffix(address, ".git")
}

// inArchive is where the address of an archive of a repository goes on past
// the repository's own.
var inArchive = regexp.MustCompile(`(/-)?/(archive|releases/download|tarball|zipball|tar\.gz|zip)(/.*)?$`)

// archived is the key of the repository that the key of an archive's address
// is of.
func archived(key string) string {
	return inArchive.ReplaceAllString(strings.Replace(key, "codeload.github.com/", "github.com/", 1), "")
}

// maxTask is how many bytes of facts a model turn is given: with the escaping
// of the turn's input, the earlier proposals and the instructions it stays
// within what a turn takes.
const maxTask = 120_000

// Task words the facts for a model. Every text of a repository is a value in
// JSON, so none of it can pose as anything else. What was cut to stay within
// maxTask is in the notes; code keeps all of it.
func (f *Facts) Task() (string, []string) {
	type repo struct {
		Path      string   `json:"repository"`
		Languages []string `json:"languages,omitempty"`
		Files     int      `json:"files"`
		Remote    string   `json:"remote,omitempty"`
		Readme    string   `json:"readme,omitempty"`
	}
	type held struct {
		Name         string   `json:"project"`
		Repositories []string `json:"repositories,omitempty"`
	}
	fresh, left := f.New()
	var existing []held
	in := map[string]int{}
	taken := map[string]bool{}
	for _, r := range f.Repositories {
		if r.Held == nil {
			continue
		}
		i, ok := in[r.Held.ID]
		if !ok {
			i = len(existing)
			in[r.Held.ID] = i
			existing = append(existing, held{Name: r.Held.Name})
		}
		existing[i].Repositories = append(existing[i].Repositories, r.Path)
		taken[r.Path] = true
	}
	for _, r := range fresh {
		taken[r.Path] = true
	}
	most, all := 0, 0 // dependencies of one repository, and of all
	needs := map[string]int{}
	for _, d := range f.Dependencies {
		if taken[d.From] && taken[d.To] {
			needs[d.From]++
			most, all = max(most, needs[d.From]), all+1
		}
	}

	// What is cut, one step after another until the task fits.
	cut := struct {
		readme, needs, projects int
		members, details        bool
	}{readme: maxReadme, needs: most, projects: len(existing), members: true, details: true}
	given := 0
	encode := func() string {
		list := []repo{}
		for _, r := range fresh {
			x := repo{Path: r.Path, Files: r.Files}
			if cut.details {
				x.Languages, x.Remote = r.Languages, remoteKey(r.Remote)
			}
			if cut.readme > 0 {
				x.Readme = tool.Line(r.Readme, cut.readme)
			}
			list = append(list, x)
		}
		var projects []held
		for _, p := range existing[:cut.projects] {
			if !cut.members {
				p.Repositories = nil
			}
			projects = append(projects, p)
		}
		deps := map[string][]string{}
		given = 0
		for _, d := range f.Dependencies {
			if taken[d.From] && taken[d.To] && len(deps[d.From]) < cut.needs {
				deps[d.From] = append(deps[d.From], d.To)
				given++
			}
		}
		data, err := json.Marshal(map[string]any{"existing_projects": projects, "repositories": list, "declared_dependencies": deps})
		if err != nil {
			panic(err) // only plain values are given
		}
		return string(data)
	}
	task := encode()
	over := func() bool { return len(task) > maxTask }
	for _, size := range []int{300, 120, 0} {
		if over() {
			cut.readme = size
			task = encode()
		}
	}
	for over() && cut.needs > 0 {
		cut.needs /= 2
		task = encode()
	}
	if over() {
		cut.members = false
		task = encode()
	}
	if over() {
		cut.details = false
		task = encode()
	}
	for over() && cut.projects > 0 {
		cut.projects /= 2
		task = encode()
	}

	var notes []string
	say := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	if cut.readme < maxReadme {
		say("the READMEs were cut to %d bytes each for the model, to fit its turn", cut.readme)
	}
	if given < all {
		say("%d of the %d declared dependencies are left out of what the model is given, to fit its turn; the plan keeps every one", all-given, all)
	}
	if !cut.members && len(existing) > 0 {
		say("the model is not told which repositories the existing projects hold, to fit its turn")
	}
	if !cut.details {
		say("the model is not told the languages and remotes of the repositories, to fit its turn")
	}
	if n := len(existing) - cut.projects; n > 0 {
		say("%d existing projects are not named to the model, to fit its turn: it adds nothing to them", n)
	}
	if left > 0 {
		say("%d repositories are past what one run takes (%d, fewer when their paths are long): run 'lgts .' again for them", left, maxRepositories)
	}
	return task, notes
}

// localPath is the folder that a URL of this machine names, or "".
func localPath(remote string) string {
	remote = strings.TrimPrefix(remote, "git+")
	remote, _, _ = strings.Cut(remote, "#")
	if strings.HasPrefix(remote, "file:") {
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		remote = u.Path
	}
	if !filepath.IsAbs(remote) {
		return ""
	}
	return remote
}
