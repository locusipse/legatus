package tool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What the person's git says in a folder is what a step's git says there, in a
// home that is empty.
func TestGitSettingsInAnEmptyHome(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	for _, v := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(v, "")
		os.Unsetenv(v)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	// Names with what a configuration file and a pattern take as their own.
	plain, own, included, fresh := filepath.Join(root, "plain"), filepath.Join(root, "own"),
		filepath.Join(root, "work [1]*"), filepath.Join(root, "fresh")
	for _, dir := range []string{home + "/.config/git", plain, own, included, fresh} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatal(args, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	write(home+"/.gitconfig", "[user]\n\tname = \"A \\\"B\\\" #1\"\n\temail = a@example.invalid\n[init]\n\tdefaultBranch = trunk\n"+
		"[includeIf \"gitdir:"+root+"/work \\\\[1]\\\\*/.git\"]\n\tpath = work\n")
	write(home+"/work", "[user]\n\temail = work@example.invalid\n")
	write(home+"/.config/git/ignore", "junk\n")
	for _, dir := range []string{plain, own, included} {
		git(dir, "init", "-q")
		write(dir+"/junk", "")
	}
	git(own, "config", "user.name", "Own")
	folders := []string{plain, own, included}

	// idents is what git says in each folder, and what it ignores there.
	idents := func() (all []string) {
		for _, dir := range folders {
			author, _, _ := strings.Cut(git(dir, "var", "GIT_AUTHOR_IDENT"), ">")
			committer, _, _ := strings.Cut(git(dir, "var", "GIT_COMMITTER_IDENT"), ">")
			all = append(all, author+"|"+committer+"|"+git(dir, "status", "--porcelain"))
		}
		return all
	}
	before := idents()
	if want := `A "B" #1 <work@example.invalid`; !strings.HasPrefix(before[2], want) {
		t.Fatal("the conditional include is not in effect", before)
	}
	given, err := ReadGitSettings(ctx, folders...)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", t.TempDir())
	if CanCommit(ctx, plain) == nil {
		t.Fatal("an identity in an empty home")
	}
	release, err := UseGitSettings(given)
	if err != nil {
		t.Fatal(err)
	}
	if after := idents(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("%q\nwas\n%q", after, before)
	}
	git(fresh, "init", "-q")
	if branch := git(fresh, "symbolic-ref", "--short", "HEAD"); branch != "trunk" {
		t.Error(branch)
	}
	config := os.Getenv("GIT_CONFIG_GLOBAL")
	release()
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Error("left behind", config)
	}

	// A variable of theirs wins over a repository's own name, in a step too.
	t.Setenv("HOME", home)
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	t.Setenv("GIT_AUTHOR_NAME", "Env")
	t.Setenv("GIT_COMMITTER_NAME", "Env")
	before = idents()
	if !strings.HasPrefix(before[1], "Env <") || !strings.Contains(before[1], "|Env <") {
		t.Fatal("the variables are not in effect", before)
	}
	given, err = ReadGitSettings(ctx, folders...)
	if err != nil {
		t.Fatal(err)
	}
	os.Unsetenv("GIT_AUTHOR_NAME")
	os.Unsetenv("GIT_COMMITTER_NAME")
	t.Setenv("HOME", t.TempDir())
	release, err = UseGitSettings(given)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if after := idents(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("%q\nwas\n%q", after, before)
	}
}
