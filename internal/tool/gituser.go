package tool

// A run of Centurion has an empty home, so git in its steps reads nothing of
// the person's own configuration. The command they type reads what the steps
// need of it, and a step gives that to every git it starts as its global
// configuration. A repository's own configuration still wins there.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// GitSettingsVar is the variable a step is given the settings in; the
// workflows' grants allow it.
const GitSettingsVar = "LGTS_GIT"

// identityVars are the variables of a person's that say who commits. Git takes
// them over every configuration, a repository's too, and so does a step's.
var identityVars = []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"}

// gitSettings is what GitSettingsVar holds.
type gitSettings struct {
	// Everywhere is what git says outside every repository.
	Everywhere gitUser `json:"everywhere"`
	// DefaultBranch names the branch of a new repository, such as that of a
	// new project.
	DefaultBranch string `json:"default_branch,omitempty"`
	// Folders is by Git directory, those where git says something else, as
	// with a repository's own settings or a conditional include.
	Folders map[string]gitUser `json:"folders,omitempty"`
	// Set are those of identityVars that are set.
	Set map[string]string `json:"set,omitempty"`
}

type gitUser struct {
	AuthorName     string `json:"author_name,omitempty"`
	AuthorEmail    string `json:"author_email,omitempty"`
	CommitterName  string `json:"committer_name,omitempty"`
	CommitterEmail string `json:"committer_email,omitempty"`
	Ignore         string `json:"ignore,omitempty"` // the file of their ignore patterns
}

// gitSay is what a git command says in dir, "" when it fails.
func gitSay(ctx context.Context, dir string, args ...string) string {
	out, err := GitRead(ctx, dir, nil, args...)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\r\n")
}

// ident is the name and email of "git var", which git may not guess.
func ident(ctx context.Context, dir, variable string) (name, email string) {
	// "Name <email> seconds zone"
	said := gitSay(ctx, dir, "-c", "user.useConfigOnly=true", "var", variable)
	open, end := strings.LastIndex(said, " <"), strings.LastIndex(said, "> ")
	if open < 0 || end < open {
		return "", ""
	}
	return said[:open], said[open+2 : end]
}

func readGitUser(ctx context.Context, dir string) gitUser {
	var u gitUser
	u.AuthorName, u.AuthorEmail = ident(ctx, dir, "GIT_AUTHOR_IDENT")
	u.CommitterName, u.CommitterEmail = ident(ctx, dir, "GIT_COMMITTER_IDENT")
	path := gitSay(ctx, dir, "config", "--path", "--get", "core.excludesFile")
	if path == "" {
		// Git's default.
		base := os.Getenv("XDG_CONFIG_HOME")
		if home, err := os.UserHomeDir(); base == "" && err == nil {
			base = filepath.Join(home, ".config")
		}
		path = filepath.Join(base, "git", "ignore")
		if _, err := os.Stat(path); err != nil {
			path = ""
		}
	}
	if filepath.IsAbs(path) {
		u.Ignore = path
	}
	return u
}

// ReadGitSettings is the value of GitSettingsVar for steps that work in the
// folders.
func ReadGitSettings(ctx context.Context, folders ...string) (string, error) {
	s := gitSettings{
		Everywhere:    readGitUser(ctx, "/"),
		DefaultBranch: gitSay(ctx, "/", "config", "--get", "init.defaultBranch"),
		Folders:       map[string]gitUser{},
		Set:           map[string]string{},
	}
	for _, name := range identityVars {
		if v := os.Getenv(name); v != "" {
			s.Set[name] = v
		}
	}
	for _, dir := range folders {
		git := gitSay(ctx, dir, "rev-parse", "--absolute-git-dir")
		if u := readGitUser(ctx, dir); git != "" && u != s.Everywhere {
			s.Folders[git] = u
		}
	}
	data, err := json.Marshal(s)
	return string(data), err
}

// CanCommit fails when git has no identity to commit with in a folder. "/"
// asks for the one outside every repository.
func CanCommit(ctx context.Context, dir string) error {
	for _, v := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		if _, err := GitRead(ctx, dir, nil, "-c", "user.useConfigOnly=true", "var", v); err != nil {
			where := ""
			if dir != "/" {
				where = " in " + Quoted(dir)
			}
			return fmt.Errorf("git has no identity to commit with%s, and nothing was started. Set one with\n"+
				"  git config --global user.name \"Your Name\"\n"+
				"  git config --global user.email you@example.com", where)
		}
	}
	return nil
}

// UseGitSettings makes every git that this process starts from now on read the
// settings given as its global configuration, and sets the identity variables
// they hold. release removes the files it wrote for that.
func UseGitSettings(given string) (release func(), err error) {
	var s gitSettings
	if err := json.Unmarshal([]byte(given), &s); err != nil {
		return nil, fmt.Errorf("%s: %w", GitSettingsVar, err)
	}
	dir, err := os.MkdirTemp("", "lgts-git-")
	if err != nil {
		return nil, err
	}
	release = func() { _ = os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			release()
		}
	}()
	// One identity under [user] is what a repository's own user.name replaces.
	// author.name and committer.name would win over that, so they are written
	// only for a person who has two.
	two := false
	for _, u := range s.Folders {
		two = two || u.AuthorName != u.CommitterName || u.AuthorEmail != u.CommitterEmail
	}
	two = two || s.Everywhere.AuthorName != s.Everywhere.CommitterName || s.Everywhere.AuthorEmail != s.Everywhere.CommitterEmail

	var b strings.Builder
	b.WriteString(s.Everywhere.config(two))
	if s.DefaultBranch != "" {
		fmt.Fprintf(&b, "[init]\n\tdefaultBranch = %s\n", configValue(s.DefaultBranch))
	}
	folders := make([]string, 0, len(s.Folders))
	for git := range s.Folders {
		folders = append(folders, git)
	}
	slices.Sort(folders)
	for i, git := range folders {
		file := filepath.Join(dir, fmt.Sprintf("folder-%d", i))
		if err := os.WriteFile(file, []byte(s.Folders[git].config(two)), 0o600); err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "[includeIf %s]\n\tpath = %s\n", configValue("gitdir:"+globLiteral(git)), configValue(file))
	}
	global := filepath.Join(dir, "config")
	if err := os.WriteFile(global, []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	for _, name := range identityVars {
		if v := s.Set[name]; v != "" {
			if err := os.Setenv(name, v); err != nil {
				return nil, err
			}
		}
	}
	return release, os.Setenv("GIT_CONFIG_GLOBAL", global)
}

// config is the identity and the ignore file as a configuration file.
func (u gitUser) config(two bool) string {
	var b strings.Builder
	section := func(name, user, email string) {
		if user != "" {
			fmt.Fprintf(&b, "[%s]\n\tname = %s\n\temail = %s\n", name, configValue(user), configValue(email))
		}
	}
	if two {
		section("author", u.AuthorName, u.AuthorEmail)
		section("committer", u.CommitterName, u.CommitterEmail)
	} else {
		section("user", u.AuthorName, u.AuthorEmail)
	}
	if u.Ignore != "" {
		fmt.Fprintf(&b, "[core]\n\texcludesFile = %s\n", configValue(u.Ignore))
	}
	return b.String()
}

// configValue quotes a value, or a subsection, of a configuration file.
func configValue(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// globLiteral is the pattern that matches only s.
func globLiteral(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}
