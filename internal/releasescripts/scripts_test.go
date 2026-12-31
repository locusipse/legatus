// Package releasescripts_test tests the release scripts under release/ that
// need no build. Nothing is built, downloaded or published: archives are
// fake, gh and the build tools are stand-ins on PATH, and the repository is a
// copy with a local origin.
package releasescripts_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

var platforms = []string{"darwin-arm64", "linux-arm64", "linux-x86_64"}

const gh = `#!/bin/sh
printf '%s\n' "$*" >>"$FAKE_GH_LOG"
case "$1 $2" in
"auth status") exit 0 ;;
"api repos/"*) exit 0 ;;
"release view")
	[ -n "${FAKE_GH_EXISTING:-}" ] || exit 1
	case "$*" in *--json*) printf '%s\n' $FAKE_GH_EXISTING ;; esac
	exit 0 ;;
"release download")
	while [ $# -gt 0 ]; do
		case $1 in -p) name=$2; shift 2 ;; -D) dir=$2; shift 2 ;; *) shift ;; esac
	done
	if [ -f "${FAKE_GH_SAME_DIR:-/nonexistent}/$name" ]; then
		cp "$FAKE_GH_SAME_DIR/$name" "$dir/$name"
	else
		printf 'different\n' >"$dir/$name"
	fi
	exit 0 ;;
esac
exit 0
`

type repo struct {
	t                    *testing.T
	root, dir, bin, dist string
	env                  []string
}

// write makes path a new regular file. It never writes through what is there:
// it refuses a link, which may lead to a program of the machine.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	switch st, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		t.Fatal(err)
	case !st.Mode().IsRegular():
		t.Fatalf("%s is not a regular file; not written", path)
	default:
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(content)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// goTool is the absolute path of the go that runs these tests.
func goTool(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("go")
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func run(t *testing.T, dir string, env []string, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// copyLicences copies to dir what notices.sh reads of vendor/: modules.txt and
// the licence files.
func copyLicences(t *testing.T, dir string) {
	t.Helper()
	vendor := os.DirFS("../../vendor")
	err := fs.WalkDir(vendor, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		for _, prefix := range []string{"modules.txt", "LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS"} {
			if strings.HasPrefix(d.Name(), prefix) {
				data, err := fs.ReadFile(vendor, path)
				if err != nil {
					return err
				}
				write(t, filepath.Join(dir, path), string(data))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// newRepo copies release/, install.sh and the vendored licences into a
// repository with a pushed commit.
func newRepo(t *testing.T) *repo {
	t.Helper()
	root := t.TempDir()
	r := &repo{t: t, root: root, dir: filepath.Join(root, "repo"), bin: filepath.Join(root, "bin"), dist: filepath.Join(root, "dist")}
	r.env = []string{
		"HOME=" + filepath.Join(root, "home"), "PATH=" + r.bin + ":/usr/bin:/bin", "TMPDIR=" + root,
		"FAKE_GH_LOG=" + filepath.Join(root, "gh.log"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GOTOOLCHAIN=local", "GO=" + goTool(t),
	}
	for _, d := range []string{r.dir, r.bin, r.dist, filepath.Join(root, "home")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, pattern := range []string{"../../release/*", "../../release/toolchain/*", "../../release/notices/*", "../../install.sh", "../../workflows/*", "../../workflows/*/*"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatal(pattern, err)
		}
		for _, f := range files {
			if st, err := os.Stat(f); err != nil || st.IsDir() {
				continue
			}
			write(t, filepath.Join(r.dir, strings.TrimPrefix(f, "../../")), read(t, f))
		}
	}
	copyLicences(t, filepath.Join(r.dir, "vendor"))
	copyPlugin(t, r)
	write(t, filepath.Join(r.bin, "gh"), gh)
	origin := filepath.Join(root, "origin.git")
	r.git(root, "init", "-q", "--bare", origin)
	r.git(r.dir, "init", "-q", "-b", "main")
	r.commit("copy")
	r.git(r.dir, "remote", "add", "origin", origin)
	r.git(r.dir, "push", "-q", "origin", "main")
	return r
}

func (r *repo) git(dir string, args ...string) {
	r.t.Helper()
	args = append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)
	if out, err := run(r.t, dir, r.env, "git", args...); err != nil {
		r.t.Fatal(out, err)
	}
}

func (r *repo) commit(message string) {
	r.t.Helper()
	r.git(r.dir, "add", "-A")
	r.git(r.dir, "commit", "-q", "-m", message)
}

func (r *repo) script(name string, args ...string) string {
	r.t.Helper()
	out, err := r.try(name, args...)
	if err != nil {
		r.t.Fatal(name, args, err, out)
	}
	return out
}

func (r *repo) try(name string, args ...string) (string, error) {
	r.t.Helper()
	return run(r.t, r.root, r.env, "sh", append([]string{filepath.Join(r.dir, "release", name)}, args...)...)
}

func (r *repo) refuses(want, name string, args ...string) {
	r.t.Helper()
	out, err := r.try(name, args...)
	if err == nil || !strings.Contains(out, want) {
		r.t.Fatalf("%s: %v, want %q in\n%s", name, err, want, out)
	}
}

var versions = map[string]string{"forma": "0.3.0", "planar": "0.2.0", "centurion": "0.4.0", "centurion-explorer": "0.4.0", "planar-explorer": "0.1.0"}

// archives fills dist with a fake release, with program as lgs for this
// machine.
func (r *repo) archives(program []byte) {
	r.t.Helper()
	comps := fake.Standard("1")
	for _, p := range platforms {
		for c, v := range versions {
			write(r.t, filepath.Join(r.dist, c+"-"+v+"-"+p+".tar.gz"), string(fake.Archive(r.t, comps[c])))
		}
		body := "stand-in for " + p + "\n"
		if p == host() && program != nil {
			body = string(program)
		}
		write(r.t, filepath.Join(r.dist, "lgs-"+p), body)
	}
	write(r.t, filepath.Join(r.dist, "forma-explorer.version"), "0.2.0\n")
	r.script("build-workflows.sh", append([]string{"2027.1.0", r.dist}, platforms...)...)
}

func host() string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	return runtime.GOOS + "-" + arch
}

func TestTheManifestListsEveryArchiveAndInstalls(t *testing.T) {
	if !slices.Contains(platforms, host()) {
		t.Skip("no release is built for " + host())
	}
	r := newRepo(t)
	lgs := filepath.Join(r.root, "lgs")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-X main.version=2027.1.0", "-o", lgs, "../../cmd/lgs")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	r.archives([]byte(read(t, lgs)))
	r.script("manifest.sh", "2027.1.0", r.dist)
	manifest := read(t, filepath.Join(r.dist, "release.txt"))
	for _, want := range []string{
		"format 1\n", "release 2027.1.0\n", "forma-explorer 0.2.0\n",
		"asset legatus 2027.1.0 linux-arm64 locusipse/legatus v2027.1.0 legatus-2027.1.0-linux-arm64.tar.gz ",
		"asset planar 0.2.0 linux-x86_64 locusipse/planar v0.2.0 planar-0.2.0-linux-x86_64.tar.gz ",
		"asset centurion-explorer 0.4.0 darwin-arm64 locusipse/centurion-explorer v0.4.0 ",
		"asset planar-explorer 0.1.0 darwin-arm64 locusipse/planar-explorer v0.1.0 ",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("no %q in\n%s", want, manifest)
		}
	}
	if n := strings.Count(manifest, "\nasset "); n != 18 {
		t.Errorf("%d assets", n)
	}
	sums := read(t, filepath.Join(r.dist, "SHA256SUMS"))
	for _, name := range []string{"release.txt", "install.sh", "THIRD-PARTY-NOTICES.txt", "lgs-darwin-arm64", "lgs-linux-arm64", "lgs-linux-x86_64"} {
		if !strings.Contains(sums, "  "+name+"\n") {
			t.Errorf("SHA256SUMS lacks %s", name)
		}
	}
	// The folder is a complete release for install.sh.
	if out, err := run(t, r.root, r.env, "sh", filepath.Join(r.dist, "install.sh"), "--from-dir", r.dist); err != nil {
		t.Fatal(out, err)
	}
	if out, err := run(t, r.root, r.env, filepath.Join(r.root, "home", ".legatus", "bin", "lgs"), "check"); err != nil {
		t.Fatal(out, err)
	}
	// The installer puts the licences in place with the rest of share/.
	read(t, filepath.Join(r.root, "home", ".legatus", "share", "legatus", "THIRD-PARTY-NOTICES.txt"))
}

func TestTheManifestRefusesAnIncompleteRelease(t *testing.T) {
	for want, spoil := range map[string]func(r *repo){
		"no lgs-linux-x86_64": func(r *repo) { os.Remove(filepath.Join(r.dist, "lgs-linux-x86_64")) },
		"not a component archive": func(r *repo) {
			write(r.t, filepath.Join(r.dist, "other-1.0-linux-arm64.tar.gz"), "x")
		},
		"expected one planar archive":    func(r *repo) { os.Remove(filepath.Join(r.dist, "planar-0.2.0-linux-arm64.tar.gz")) },
		"missing Forma Explorer version": func(r *repo) { os.Remove(filepath.Join(r.dist, "forma-explorer.version")) },
	} {
		t.Run(want, func(t *testing.T) {
			r := newRepo(t)
			r.archives(nil)
			spoil(r)
			r.refuses(want, "manifest.sh", "2027.1.0", r.dist)
		})
	}
}

func TestPublishing(t *testing.T) {
	r := newRepo(t)
	r.archives(nil)
	r.script("manifest.sh", "2027.1.0", r.dist)

	t.Run("a dry run changes nothing", func(t *testing.T) {
		out := r.script("publish.sh", "2027.1.0", r.dist)
		for _, want := range []string{
			"dry run: nothing was changed",
			"release create v0.2.0 -R locusipse/planar --verify-tag",
			"release create v0.4.0 -R locusipse/centurion --verify-tag",
			"release create v2027.1.0 -R locusipse/legatus --target",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
		if n := strings.Count(out, "would run:"); n != 6 {
			t.Errorf("%d commands", n)
		}
		for _, line := range strings.Split(out, "\n") {
			if !strings.Contains(line, "release create v2027.1.0") {
				continue
			}
			for _, asset := range []string{"/legatus-2027.1.0-linux-arm64.tar.gz", "/THIRD-PARTY-NOTICES.txt"} {
				if !strings.Contains(line, asset) {
					t.Errorf("%s is not in %s", asset, line)
				}
			}
		}
		log := read(t, filepath.Join(r.root, "gh.log"))
		if strings.Contains(log, "release create") || strings.Contains(log, "release upload") {
			t.Error(log)
		}
	})
	t.Run("a different published file is never replaced", func(t *testing.T) {
		r.env = append(r.env, "FAKE_GH_EXISTING=centurion-0.4.0-darwin-arm64.tar.gz")
		r.refuses("already has a different centurion-0.4.0-darwin-arm64.tar.gz", "publish.sh", "2027.1.0", r.dist)
	})
	t.Run("only what is missing is uploaded", func(t *testing.T) {
		r.env = append(r.env, "FAKE_GH_SAME_DIR="+r.dist)
		out := r.script("publish.sh", "2027.1.0", r.dist)
		var upload string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "would run: gh release upload v0.4.0 -R locusipse/centurion ") {
				upload = line
			}
		}
		if !strings.Contains(upload, "linux-arm64") || strings.Contains(upload, "darwin-arm64") {
			t.Error(out)
		}
	})
	t.Run("an unpushed commit is refused", func(t *testing.T) {
		write(t, filepath.Join(r.dir, "NOTE"), "x\n")
		r.commit("local")
		r.env = r.env[:len(r.env)-2]
		r.refuses("is not pushed", "publish.sh", "2027.1.0", r.dist)
	})
}

// member is the content of the file name in a gzipped tar.
func member(t *testing.T, path, name string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			t.Fatal(name, err)
		}
		if h.Name != name {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

// entries are the names in a gzipped tar.
func entries(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			slices.Sort(names)
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, strings.TrimSuffix(h.Name, "/"))
	}
}

func TestBuildForma(t *testing.T) {
	r := newRepo(t)
	src, viewer := filepath.Join(r.root, "forma"), filepath.Join(r.root, "viewer")
	for _, d := range []string{"cmd", "internal/cli", "vendor", "schema", "loops"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(src, "go.mod"), "")
	write(t, filepath.Join(src, "go.sum"), "")
	// The root package and what it embeds, in folders no list here names, and a
	// file Git ignores, which no release may hold.
	write(t, filepath.Join(src, "skills.go"), "package forma\n")
	write(t, filepath.Join(src, "plugins", "forma", "skills", "a.md"), "a\n")
	write(t, filepath.Join(src, ".gitignore"), "stale\n")
	write(t, filepath.Join(src, "internal", "cli", "stale"), "old\n")
	write(t, filepath.Join(src, "loops", "a.lua"), "a\n")
	r.git(src, "init", "-q", "-b", "main")
	r.git(src, "add", "-A")
	r.git(src, "commit", "-q", "-m", "one")
	for _, n := range []string{"index.html", "prototype.js", "private.json"} {
		write(t, filepath.Join(viewer, "dist", n), n)
	}
	write(t, filepath.Join(r.bin, "npm"), "#!/bin/sh\nexit 0\n")
	write(t, filepath.Join(r.bin, "go"), `#!/bin/sh
set -e
test "$CGO_ENABLED" = 0
test -s internal/cli/explorer_dist/index.html
test -d loops
test -s skills.go
test -s plugins/forma/skills/a.md
test ! -e internal/cli/stale
test ! -e internal/cli/explorer_dist/private.json
case " $* " in *" -ldflags -X github.com/locusipse/forma/internal/cli.Version=1.1 "*) ;; *) echo "no version: $*" >&2; exit 1 ;; esac
while [ "$1" != -o ]; do shift; done
echo "$GOOS-$GOARCH" > "$2"
`)
	said := r.script("build-forma.sh", append([]string{src, "v1.1", viewer, "v2.2", r.dist}, platforms...)...)
	if !strings.Contains(said, "no licence notices") {
		t.Error(said)
	}
	if got := read(t, filepath.Join(r.dist, "forma-explorer.version")); got != "2.2\n" {
		t.Error(got)
	}
	for _, p := range platforms {
		if got := entries(t, filepath.Join(r.dist, "forma-1.1-"+p+".tar.gz")); !slices.Equal(got, []string{"bin", "bin/forma"}) {
			t.Error(got)
		}
	}

	with := []string{"THIRD-PARTY-NOTICES.txt", "bin", "bin/forma"}
	packs := func(want string) {
		t.Helper()
		r.script("build-forma.sh", src, "v1.1", viewer, "v2.2", r.dist, "linux-arm64")
		archive := filepath.Join(r.dist, "forma-1.1-linux-arm64.tar.gz")
		if got := entries(t, archive); !slices.Equal(got, with) {
			t.Error(got)
		}
		if got := member(t, archive, "THIRD-PARTY-NOTICES.txt"); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	write(t, filepath.Join(viewer, "dist", "THIRD-PARTY-NOTICES.txt"), "page\n")
	packs("page\n")
	write(t, filepath.Join(src, "scripts", "notices.sh"), "#!/bin/sh\n{ echo forma; cat \"$2\"; } >\"$1\"\n")
	packs("forma\npage\n")
	if err := os.Remove(filepath.Join(viewer, "dist", "THIRD-PARTY-NOTICES.txt")); err != nil {
		t.Fatal(err)
	}
	r.refuses("writes none", "build-forma.sh", src, "v1.1", viewer, "v2.2", r.dist, "linux-arm64")
}

func TestBuildWorkflows(t *testing.T) {
	r := newRepo(t)
	// What a checkout gathers and an install must not get.
	write(t, filepath.Join(r.dir, "plugins", "legatus", ".DS_Store"), "x")
	write(t, filepath.Join(r.dir, "plugins", "legatus", "skills", "__pycache__", "x.pyc"), "x")
	r.script("build-workflows.sh", "2027.1.0", r.dist, "linux-arm64")
	want := []string{"share", "share/legatus", "share/legatus/THIRD-PARTY-NOTICES.txt", "share/legatus/workflows", "share/legatus/workflows/workflows.json",
		"share/legatus/.claude-plugin/marketplace.json", "share/legatus/plugins/legatus/LICENSE",
		"share/legatus/plugins/legatus/plugin.json", "share/legatus/plugins/legatus/.claude-plugin/plugin.json",
		"share/legatus/plugins/legatus/.codex-plugin/plugin.json", "share/legatus/plugins/legatus/skills/settings/SKILL.md",
		"share/legatus/plugins/legatus/agents/settings-advisor.md", "share/legatus/plugins/legatus/references/cli.md",
		"share/legatus/plugins/legatus/references/hosts.md"}
	got := entries(t, filepath.Join(r.dist, "legatus-2027.1.0-linux-arm64.tar.gz"))
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("no %s in %v", name, got)
		}
	}
	if !slices.Contains(got, "share/legatus/workflows/build/main.lua") {
		t.Errorf("no workflow in %v", got)
	}
	for _, name := range got {
		if strings.Contains(name, "/._") || strings.HasPrefix(name, "bin") || strings.Contains(name, "_eval.lua") || strings.Contains(name, "testdata") ||
			strings.Contains(name, "evals") || strings.Contains(name, "__pycache__") || strings.Contains(name, ".DS_Store") || strings.Contains(name, "rehearsal.json") {
			t.Errorf("%s is in the archive", name)
		}
	}
}

// copyPlugin gives r the plugin and the marketplace file that lists it.
func copyPlugin(t *testing.T, r *repo) {
	t.Helper()
	for _, dir := range []string{"plugins", ".claude-plugin"} {
		err := filepath.WalkDir(filepath.Join("../..", dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			write(t, filepath.Join(r.dir, strings.TrimPrefix(filepath.ToSlash(p), "../../")), read(t, p))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildPlanar(t *testing.T) {
	r := newRepo(t)
	src := filepath.Join(r.root, "planar")
	write(t, filepath.Join(src, "Makefile"), `.PHONY: dist
dist:
	mkdir -p dist
	for f in planar-aarch64-macos planar-aarch64-linux-musl planar-x86_64-linux-musl; do echo $$f > dist/$$f; done
	cd dist && shasum -a 256 planar-* > SHA256SUMS
`)
	said := r.script("build-planar.sh", append([]string{src, "v0.2.0", r.dist}, platforms...)...)
	if !strings.Contains(said, "no licence notices") {
		t.Error(said)
	}
	for _, p := range platforms {
		if got := entries(t, filepath.Join(r.dist, "planar-0.2.0-"+p+".tar.gz")); !slices.Equal(got, []string{"bin", "bin/planar"}) {
			t.Error(got)
		}
	}
	write(t, filepath.Join(src, "dist", "THIRD-PARTY-NOTICES.txt"), "planar's\n")
	r.script("build-planar.sh", src, "v0.2.0", r.dist, "linux-arm64")
	archive := filepath.Join(r.dist, "planar-0.2.0-linux-arm64.tar.gz")
	if got := member(t, archive, "THIRD-PARTY-NOTICES.txt"); got != "planar's\n" {
		t.Error(got)
	}
	write(t, filepath.Join(src, "Makefile"), ".PHONY: dist\ndist:\n\techo changed >> dist/planar-aarch64-macos\n")
	r.refuses("does not match dist/SHA256SUMS", "build-planar.sh", src, "v0.2.0", r.dist, "darwin-arm64")
}

func TestBuildCenturion(t *testing.T) {
	program := "#!/bin/sh\necho ok\n"
	build := func(t *testing.T, files ...string) (*repo, string, error) {
		r := newRepo(t)
		installed := filepath.Join(r.root, "installed")
		for _, f := range files {
			write(t, filepath.Join(installed, f), program)
		}
		write(t, filepath.Join(r.bin, "cmake"), `#!/bin/sh
while [ $# -gt 0 ]; do
	case $1 in --prefix) prefix=$2; shift 2 ;; *) shift ;; esac
done
if [ -n "${prefix:-}" ]; then
	mkdir -p "$prefix"
	cp -R "`+installed+`/." "$prefix/"
fi
`)
		write(t, filepath.Join(r.bin, "llvm-strip"), "#!/bin/sh\nexit 0\n")
		write(t, filepath.Join(r.bin, "readelf"), "#!/bin/sh\nexit 0\n")
		src := filepath.Join(r.root, "src")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := r.try("build-centurion.sh", src, "0.2.0", "linux-arm64", r.dist)
		return r, out, err
	}
	for _, missing := range []string{"centurion", "centuriond"} {
		other := map[string]string{"centurion": "bin/centuriond", "centuriond": "bin/centurion"}[missing]
		if _, out, err := build(t, other); err == nil || !strings.Contains(out, "did not install bin/"+missing) {
			t.Error(out, err)
		}
	}
	for share, want := range map[string][]string{
		"share/centurion/plugin.json": {"bin", "bin/centurion", "bin/centuriond", "share", "share/centurion", "share/centurion/plugin.json"},
		"":                            {"bin", "bin/centurion", "bin/centuriond"},
	} {
		files := []string{"bin/centurion", "bin/centuriond"}
		if share != "" {
			files = append(files, share)
		}
		r, out, err := build(t, files...)
		if err != nil {
			t.Fatal(out, err)
		}
		if got := entries(t, filepath.Join(r.dist, "centurion-0.2.0-linux-arm64.tar.gz")); !slices.Equal(got, want) {
			t.Error(got)
		}
	}
}

// pinNode puts a Node.js download for platform, in the
// cache, with node as its program, and pins it in this copy.
func (r *repo) pinNode(platform, node string) {
	t := r.t
	t.Helper()
	pkg := filepath.Join(r.root, "node-pkg")
	name := "node-v1.0.0-" + strings.Replace(platform, "x86_64", "x64", 1)
	write(t, filepath.Join(pkg, name, "bin", "node"), node)
	write(t, filepath.Join(pkg, name, "LICENSE"), "license\n")
	cache := filepath.Join(r.dir, "build", "cache", name+".tar.gz")
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, pkg, r.env, "tar", "-czf", cache, name); err != nil {
		t.Fatal(out, err)
	}
	pins := filepath.Join(r.dir, "release", "versions.env")
	write(t, pins, read(t, pins)+"NODE_VERSION=1.0.0\nNODE_SHA256_"+strings.ToUpper(strings.ReplaceAll(platform, "-", "_"))+"="+fake.Sum([]byte(read(t, cache)))+"\n")
}

func TestBuildExplorerAddsNoAppleDoubleFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS tar adds them")
	}
	r := newRepo(t)
	write(t, filepath.Join(r.bin, "npm"), "#!/bin/sh\n[ \"$1 $2\" = \"run build\" ] && mkdir -p dist && echo js >dist/server.js\nexit 0\n")
	src := filepath.Join(r.root, "explorer")
	for _, n := range []string{"package.json", "package-lock.json", "src/style.css"} {
		write(t, filepath.Join(src, n), "{}\n")
		if out, err := run(t, src, r.env, "xattr", "-w", "user.test", "1", n); err != nil {
			t.Fatal(out, err)
		}
	}
	r.pinNode("linux-arm64", "#!/bin/sh\n")
	r.script("build-explorer.sh", src, "0.1.0", r.dist, "linux-arm64")
	names := entries(t, filepath.Join(r.dist, "centurion-explorer-0.1.0-linux-arm64.tar.gz"))
	for _, want := range []string{"bin/centurion-explorer", "app/dist/server.js", "node/bin/node"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s in %v", want, names)
		}
	}
	for _, n := range names {
		if strings.HasPrefix(filepath.Base(n), "._") {
			t.Error(n)
		}
	}
}

func TestBuildPlanarExplorer(t *testing.T) {
	r := newRepo(t)
	write(t, filepath.Join(r.bin, "npm"), `#!/bin/sh
[ "$1 $2" = "run build" ] || exit 0
mkdir -p dist/src dist/web dist/tests
echo js >dist/src/main.js
echo js >dist/src/main.test.js
echo html >dist/web/index.html
`)
	src := filepath.Join(r.root, "page")
	write(t, filepath.Join(src, "package.json"), "{}\n")
	write(t, filepath.Join(src, "package-lock.json"), "{}\n")
	r.pinNode("linux-arm64", "#!/bin/sh\nprintf '%s\\n' \"$@\"\n")
	r.script("build-planar-explorer.sh", src, "0.1.0", r.dist, "linux-arm64")
	archive := filepath.Join(r.dist, "planar-explorer-0.1.0-linux-arm64.tar.gz")
	names := entries(t, archive)
	for _, want := range []string{"bin/planar-explorer", "app/package.json", "app/dist/src/main.js", "app/dist/web/index.html", "control.cjs", "node/bin/node", "node/LICENSE"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s in %v", want, names)
		}
	}
	for _, n := range names {
		if strings.HasSuffix(n, ".test.js") || strings.HasPrefix(n, "app/dist/tests") {
			t.Errorf("%s is in the archive", n)
		}
	}
	// The launcher passes its arguments to the page unchanged.
	root := filepath.Join(r.root, "unpacked")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, root, r.env, "tar", "-xzf", archive); err != nil {
		t.Fatal(out, err)
	}
	out, err := run(t, r.root, r.env, filepath.Join(root, "bin", "planar-explorer"), "--port", "0", "a b")
	if err != nil {
		t.Fatal(out, err)
	}
	for _, want := range []string{"--require\n", "/control.cjs\n", "/app/dist/src/main.js\n--port\n0\na b\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %s", want, out)
		}
	}
}

func TestTheExplorerLauncher(t *testing.T) {
	r := newRepo(t)
	root := filepath.Join(r.root, "explorer")
	launcher := filepath.Join(root, "bin", "centurion-explorer")
	write(t, launcher, read(t, filepath.Join(r.dir, "release", "explorer-launcher.sh")))
	write(t, filepath.Join(root, "node", "bin", "node"), "#!/bin/sh\nfor v in PORT EXPLORER_CENTURION_DATABASE EXPLORER_CENTURION_STORE EXPLORER_SOCKET EXPLORER_DAEMON_COMMAND EXPLORER_DAEMON_IDLE_EXIT; do eval \"echo $v=\\${$v}\"; done\n")
	link := filepath.Join(r.root, "link")
	if err := os.Symlink(launcher, link); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.root, "home of centurion")
	for name, tc := range map[string]struct {
		config string
		env    []string
		want   []string
	}{
		"defaults": {want: []string{"PORT=4317", "EXPLORER_CENTURION_DATABASE=" + home + "/data/centurion.db",
			"EXPLORER_SOCKET=" + home + "/data/centurion.db.sock", "EXPLORER_CENTURION_STORE=" + home + "/data/centurion-store.db", "EXPLORER_DAEMON_COMMAND=" + home + "/bin/centuriond", "EXPLORER_DAEMON_IDLE_EXIT=5m"}},
		"from config.toml": {config: "[daemon]\nidle_exit = \"9m\" # c\ndatabase = \"d/x.db\"\n[explorer]\nport = 5000 # c\n",
			want: []string{"PORT=5000", "EXPLORER_CENTURION_DATABASE=" + home + "/d/x.db", "EXPLORER_CENTURION_STORE=" + home + "/d/x-store.db", "EXPLORER_DAEMON_IDLE_EXIT=9m"}},
		"CENTURION_DATABASE and a store": {env: []string{"CENTURION_DATABASE=/env/y.db", "CENTURION_STORE=/env/s.db"},
			want: []string{"EXPLORER_CENTURION_DATABASE=/env/y.db", "EXPLORER_CENTURION_STORE=/env/s.db"}},
		"a preset store":       {env: []string{"EXPLORER_CENTURION_STORE=/mine-store.db"}, want: []string{"EXPLORER_CENTURION_STORE=/mine-store.db"}},
		"an absolute database": {config: "[daemon]\ndatabase = \"/abs/x.db\"\n", want: []string{"EXPLORER_CENTURION_DATABASE=/abs/x.db"}},
		"preset values": {config: "[explorer]\nport = 5000\n", env: []string{"PORT=6000", "EXPLORER_CENTURION_DATABASE=/mine.db", "EXPLORER_DAEMON_COMMAND=/mine"},
			want: []string{"PORT=6000", "EXPLORER_SOCKET=/mine.db.sock", "EXPLORER_DAEMON_COMMAND=/mine"}},
	} {
		t.Run(name, func(t *testing.T) {
			os.Remove(filepath.Join(home, "config.toml"))
			if tc.config != "" {
				write(t, filepath.Join(home, "config.toml"), tc.config)
			}
			env := append(append(slices.Clone(r.env), "CENTURION_HOME="+home), tc.env...)
			out, err := run(t, r.root, env, link)
			if err != nil {
				t.Fatal(out, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want+"\n") {
					t.Errorf("no %q in\n%s", want, out)
				}
			}
		})
	}
}

func TestSourceReusesACheckoutWithVendorAttributes(t *testing.T) {
	r := newRepo(t)
	upstream := filepath.Join(r.root, "up", "o", "dep.git")
	r.git(r.root, "init", "-q", "-b", "main", upstream)
	// A vendored package whose own rules would show its files as modified.
	write(t, filepath.Join(upstream, "vendor", "z", ".gitattributes"), "*.sln eol=crlf\n")
	write(t, filepath.Join(upstream, "vendor", "z", "a.sln"), "one\r\ntwo\r\n")
	// Committed as they are, as zstd's are; the clone has no such rule.
	write(t, filepath.Join(upstream, ".git", "info", "attributes"), "vendor/** -text\n")
	r.git(upstream, "add", "-A")
	r.git(upstream, "commit", "-q", "-m", "one")
	r.git(upstream, "tag", "v1.0.0")
	r.env = append(r.env, "GIT_BASE="+filepath.Join(r.root, "up")+"/")
	dest := filepath.Join(r.root, "src")
	r.script("source.sh", "o/dep", "v1.0.0", dest)
	if out := r.script("source.sh", "o/dep", "v1.0.0", dest); !strings.Contains(out, "reusing") {
		t.Error(out)
	}
}

func TestTheToolchainImageHasTheToolsCenturionConfiguresWith(t *testing.T) {
	text := read(t, "../../release/toolchain/Dockerfile")
	for _, want := range []string{"clang-format-${LLVM_MAJOR}", "clang-tidy-${LLVM_MAJOR}"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s", want)
		}
	}
}

// Every vendored module is built into lgs, so each needs its licence in the
// notices: a module added without one fails here and stops a release.
func TestTheNoticesHoldEveryVendoredLicence(t *testing.T) {
	r := newRepo(t)
	out := filepath.Join(r.root, "notices.txt")
	r.script("notices.sh", out)
	notices := read(t, out)
	modules := 0
	for _, line := range strings.Split(read(t, "../../vendor/modules.txt"), "\n") {
		module, ok := strings.CutPrefix(line, "# ")
		if !ok {
			continue
		}
		modules++
		path, _, _ := strings.Cut(module, " ")
		licences, err := filepath.Glob(filepath.Join("../../vendor", path, "LICEN[SC]E*"))
		if err != nil || len(licences) == 0 {
			t.Fatal("no licence for", path, err)
		}
		for _, f := range licences {
			if !strings.Contains(notices, "\n"+module+"\n\n"+read(t, f)) {
				t.Errorf("the notices lack the licence of %s", module)
			}
		}
	}
	if modules == 0 {
		t.Fatal("no modules")
	}
	for _, want := range []string{"The Go Authors", "UNICODE LICENSE V3", "SQLite is in the public domain", "Additional IP Rights Grant", "Alexei Boronine", "Nicholas Marriott", "Vita Nuova"} {
		if !strings.Contains(notices, want) {
			t.Errorf("the notices lack %q", want)
		}
	}
	if err := os.Remove(filepath.Join(r.dir, "vendor", "github.com", "rivo", "uniseg", "LICENSE.txt")); err != nil {
		t.Fatal(err)
	}
	r.refuses("no licence for github.com/rivo/uniseg", "notices.sh", out)

	modulesTxt := filepath.Join(r.dir, "vendor", "modules.txt")
	other := strings.Replace(read(t, "../../vendor/modules.txt"), "go-sqlite3-wasm/v6 v", "go-sqlite3-wasm/v6 v9", 1)
	if err := os.Remove(modulesTxt); err != nil {
		t.Fatal(err)
	}
	write(t, modulesTxt, other)
	r.refuses("another go-sqlite3-wasm", "notices.sh", out)
}
