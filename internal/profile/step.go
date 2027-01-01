package profile

// The steps of the workflow legatus/assess, which drafts a profile: what the
// model is given, the check of what it answered, and the writing of what a
// person approved.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/locusipse/legatus/internal/tool"
)

// A Design is what the steps ask of a project.
type Design struct {
	Folder       string
	Repositories map[string]string     // the path of each, by name
	Commands     map[string][][]string // those the evals name, by repository
}

// The most a turn is given, and the most of a question.
const (
	maxBuildFiles = 30
	maxFile       = 16000
	maxGiven      = 60000
	maxNames      = 12000
	maxSummary    = 14000
)

// buildNames are the files that say how a repository is built, by their name.
var buildNames = []string{"go.mod", "go.work", "Makefile", "makefile", "GNUmakefile", "package.json", "Cargo.toml",
	"pyproject.toml", "setup.py", "tox.ini", "CMakeLists.txt", "CMakePresets.json", "meson.build", "build.zig", "build.zig.zon",
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "justfile", "Justfile", "Taskfile.yml", "Taskfile.yaml"}

var skipped = []string{"vendor", "node_modules", "third_party", "extern", "testdata"}

// buildFiles are those of files that say how a repository is built, the ones
// nearest the root first. A path that is not UTF-8 is none: the profile, which
// is JSON, could not keep its name, and it would never match again.
func buildFiles(files []file) []file {
	var out []file
	for _, f := range files {
		base := path.Base(f.path)
		if !utf8.ValidString(f.path) || !slices.Contains(buildNames, base) && path.Ext(base) != ".mk" {
			continue
		}
		if !slices.ContainsFunc(strings.Split(path.Dir(f.path), "/"), func(dir string) bool { return slices.Contains(skipped, dir) }) {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b file) int { return strings.Count(a.path, "/") - strings.Count(b.path, "/") })
	return out
}

// A source is a build file as the turn is given it.
type source struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Cut     bool   `json:"cut,omitempty"`
	hash    string
}

// drawn are the build files of a commit that the turn is given, and the names
// of its files. The files nearest the root come first.
func drawn(ctx context.Context, repo, commit string) (given []source, names []string, err error) {
	all, err := list(ctx, repo, commit)
	if err != nil {
		return nil, nil, err
	}
	size := 0
	for _, f := range all {
		if size += len(f.path) + 3; size <= maxNames {
			names = append(names, f.path)
		}
	}
	given, room := []source{}, maxGiven
	for _, f := range buildFiles(all) {
		if len(given) == maxBuildFiles || room <= 0 {
			break
		}
		content, err := tool.GitRead(ctx, repo, nil, "--no-replace-objects", "cat-file", "blob", f.hash)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: git cat-file: %w", tool.Quoted(repo), err)
		}
		s := source{Path: f.path, Content: string(content), hash: f.hash}
		if most := min(maxFile, room); len(s.Content) > most {
			s.Content, s.Cut = s.Content[:most], true
		}
		if !utf8.ValidString(s.Content) {
			s.Content = strings.ToValidUTF8(s.Content, "?")
		}
		room -= len(s.Content)
		given = append(given, s)
	}
	return given, names, nil
}

type stepInput struct {
	Project    string `json:"project"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	// Of read: why earlier drafts were not taken.
	Feedback []json.RawMessage `json:"feedback"`
	// Of check and write: what the model answered.
	Commands []Command `json:"commands"`
	Why      string    `json:"why"`
}

type checked struct {
	OK      bool   `json:"ok"`
	Refused string `json:"refused,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// Step runs one step of legatus/assess: it reads a JSON object from in and
// writes one to out. design answers what a project is.
func Step(ctx context.Context, name string, in io.Reader, out io.Writer, design func(ctx context.Context, project string) (Design, error)) error {
	data, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		return err
	}
	var x stepInput
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	if x.Project == "" || x.Repository == "" || !isObject(x.Commit) {
		return errors.New("a step of an assessment is given a project, a repository and the full name of a commit")
	}
	d, err := design(ctx, x.Project)
	if err != nil {
		return err
	}
	repo := d.Repositories[x.Repository]
	if repo == "" {
		return fmt.Errorf("the repository %s is not on this machine", tool.Quoted(x.Repository))
	}
	given, names, err := drawn(ctx, repo, x.Commit)
	if err != nil {
		return err
	}
	var answer any
	switch name {
	case "assess-read":
		answer, err = x.read(d, given, names)
	case "assess-check":
		if bad := Check(x.Commands); bad != nil {
			answer = checked{Refused: bad.Error()}
		} else {
			answer = checked{OK: true, Summary: x.summary(d, given)}
		}
	case "assess-write":
		entry := Entry{Repository: x.Repository, Branch: x.Branch, Commit: x.Commit, Files: map[string]string{}, Commands: x.Commands}
		for _, s := range given {
			entry.Files[s.Path] = s.hash
		}
		if entry.Commands == nil {
			entry.Commands = []Command{}
		}
		// One assessment of a project runs at a time, and the file is replaced
		// whole.
		if err = Check(entry.Commands); err == nil {
			err = Keep(d.Folder, entry)
		}
		answer = map[string]any{"written": Path(d.Folder)}
	default:
		return fmt.Errorf("there is no step %q", name)
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	// A turn's task holds code: escaped for HTML it would be several times larger.
	enc.SetEscapeHTML(false)
	return enc.Encode(answer)
}

func isObject(name string) bool {
	return (len(name) == 40 || len(name) == 64) && strings.Trim(name, "0123456789abcdef") == ""
}

// read is the turn's task, as a JSON text.
func (x stepInput) read(d Design, given []source, names []string) (any, error) {
	doc, err := Load(d.Folder)
	if err != nil {
		return nil, err
	}
	// What there was before, so that what a person wrote is not lost unseen.
	var previous []Command
	// The branch's own, else one that was marked to be drafted again: a file
	// with no hash.
	for _, marked := range []bool{false, true} {
		for _, e := range doc.Profiles {
			asked := slices.Contains(slices.Collect(maps.Values(e.Files)), "")
			if e.Repository == x.Repository && (!marked && previous == nil || marked && asked || e.Branch == x.Branch) {
				previous = e.Commands
			}
		}
	}
	task := struct {
		Task       string     `json:"task"`
		Repository string     `json:"repository"`
		Files      []string   `json:"files"`
		BuildFiles []source   `json:"build_files"`
		Evals      [][]string `json:"eval_commands"`
		Previous   []Command  `json:"previous_commands"`
	}{"assess", x.Repository, names, given, d.Commands[x.Repository], previous}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(task); err != nil {
		return nil, err
	}
	return map[string]any{"task": strings.TrimSpace(b.String())}, nil
}

// summary is what the person approves.
func (x stepInput) summary(d Design, given []source) string {
	branch := "no branch, a detached HEAD"
	if x.Branch != "" {
		branch = "branch " + tool.Line(x.Branch, tool.MaxName)
	}
	lines := []string{fmt.Sprintf("The profile of %s, %s, at %s.", x.Repository, branch, x.Commit[:12]), ""}
	var files []string
	for _, s := range given {
		files = append(files, tool.Line(s.Path, tool.MaxName))
	}
	if len(files) == 0 {
		lines = append(lines, "No build file was found: it is drawn from none and never goes out of date. A build says when one is there.")
	} else {
		lines = append(lines, "Drawn from "+strings.Join(files, ", ")+". It is out of date when one of them changes, not when a build file is added.")
	}
	lines = append(lines, "", "Commands:")
	if len(x.Commands) == 0 {
		lines = append(lines, "  none: every command is light and has the build's own limit")
	}
	for _, c := range x.Commands {
		lines = append(lines, "  "+said(c.Argv)+": "+applies(c))
	}
	if evals := d.Commands[x.Repository]; len(evals) > 0 {
		lines = append(lines, "", "So each command that the evals name runs with:")
		for _, argv := range evals {
			lines = append(lines, "  "+said(argv)+": "+applies(Match(x.Commands, argv)))
		}
	}
	if why := tool.Line(x.Why, 1000); why != "" {
		lines = append(lines, "", "The model says: "+why)
	}
	end := fmt.Sprintf("\n\nlgs runs the commands the evals name and no other: this says which are heavy and how long each may take. "+
		"Approved, it is written to %s, and not committed; you may edit it. Approve it, or reject it, with a reason to have another draft.", Path(d.Folder))
	text := strings.Join(lines, "\n")
	if room := maxSummary - len(end); len(text) > room {
		text = strings.ToValidUTF8(text[:room], "") + " [cut: read the whole list in the file once written]"
	}
	return text + end
}

func said(argv []string) string {
	return tool.Line(strings.Join(argv, " "), 300)
}

func applies(c Command) string {
	weight, limit := "light", "the build's own limit"
	if c.Heavy {
		weight = "heavy"
	}
	if c.TimeoutSeconds > 0 {
		limit = "at most " + (time.Duration(c.TimeoutSeconds) * time.Second).String()
	}
	return weight + ", " + limit
}
