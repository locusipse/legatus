package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	services "github.com/locusipse/legatus/internal/faketools"
	"github.com/locusipse/legatus/internal/testenv"
)

// The tests run the built program, as a person would, in a fresh home and
// against local releases of fake tools.

// programs holds lgs built as releases 1 and 2.
var programs = map[string][]byte{}

var platform string

func TestMain(m *testing.M) {
	services.Main()
	testenv.Clear()
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	platform = runtime.GOOS + "-" + arch
	dir, err := os.MkdirTemp("", "lgs-test-")
	if err != nil {
		panic(err)
	}
	for _, rel := range []string{"1", "2"} {
		out := filepath.Join(dir, "lgs-"+rel)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-X main.version="+rel, "-o", out, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if msg, err := cmd.CombinedOutput(); err != nil {
			panic(string(msg))
		}
		cancel()
		if programs[rel], err = os.ReadFile(out); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// machine is a fresh user: a home, a folder on PATH and a release folder.
type machine struct {
	t                *testing.T
	user, tools, dir string
	legatus, release string
	env              []string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, user: filepath.Join(root, "user"), tools: filepath.Join(root, "tools"), release: filepath.Join(root, "release")}
	m.dir = root
	m.legatus = filepath.Join(m.user, ".legatus")
	for _, d := range []string{m.user, m.tools, m.release, filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing comes from the person's environment: no real tool, gh or home.
	m.env = []string{"HOME=" + m.user, "PATH=" + m.tools + ":/usr/bin:/bin", "TMPDIR=" + filepath.Join(root, "tmp"), "SHELL=/bin/zsh"}
	return m
}

func (m *machine) publish(rel string, comps fake.Components) {
	fake.Write(m.t, m.release, rel, platform, comps, programs[rel])
}

type result struct {
	out, err string
	code     int
}

func (m *machine) command(program string, args ...string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = m.env
	cmd.Dir = m.dir
	return cmd
}

func finish(t *testing.T, cmd *exec.Cmd) result {
	t.Helper()
	var out, errw bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errw
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return result{out.String(), errw.String(), cmd.ProcessState.ExitCode()}
}

func (m *machine) run(program string, args ...string) result {
	m.t.Helper()
	return finish(m.t, m.command(program, args...))
}

func (m *machine) lgs(args ...string) result {
	m.t.Helper()
	return m.run(filepath.Join(m.legatus, "bin", "lgs"), args...)
}

func (m *machine) bootstrap(args ...string) result {
	m.t.Helper()
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		m.t.Fatal(err)
	}
	return m.run("/bin/sh", append([]string{script}, args...)...)
}

func (m *machine) installed() *machine {
	m.t.Helper()
	m.publish("1", fake.Standard("1"))
	if r := m.bootstrap("--from-dir", m.release); r.code != 0 {
		m.t.Fatalf("%+v", r)
	}
	return m
}

func expect(t *testing.T, r result, code int, texts ...string) {
	t.Helper()
	all := r.out + r.err
	if r.code != code {
		t.Fatalf("exit %d, want %d\n%s", r.code, code, all)
	}
	for _, text := range texts {
		if !strings.Contains(all, text) {
			t.Fatalf("no %q in\n%s", text, all)
		}
	}
}

func TestBootstrapInstallAndHomes(t *testing.T) {
	m := newMachine(t)
	m.publish("1", fake.Standard("1"))
	r := m.bootstrap("--from-dir", m.release)
	expect(t, r, 0, "installed release 1", "add "+m.legatus+"/bin to your PATH", "ln -s")
	// The line of lgs itself does not start with its name twice.
	expect(t, r, 0, "lgs: not installed -> 1")
	if strings.Contains(r.out+r.err, "lgs: lgs:") {
		t.Error(r.err)
	}
	for _, own := range []string{".forma", ".planar", ".centurion"} {
		if _, err := os.Lstat(filepath.Join(m.user, own)); err == nil {
			t.Errorf("%s was made", own)
		}
	}
	expect(t, m.lgs("--version"), 0, "lgs 1")
	expect(t, m.lgs("check"), 0, "release 1 is up to date", "the install is sound")

	for tool, home := range map[string]string{
		"forma": "FORMA_HOME=" + m.legatus + "/forma", "planar": "PLANAR_HOME=" + m.legatus + "/planar",
		"centurion": "CENTURION_HOME=" + m.legatus + "/centurion",
	} {
		// Through lgs and straight from bin/, the home is the same.
		expect(t, m.lgs(tool, "go"), 0, "program="+tool, home+"\n")
		expect(t, m.run(filepath.Join(m.legatus, "bin", tool), "go"), 0, home+"\n")
	}
	for _, p := range []string{"centuriond", "centurion-explorer"} {
		expect(t, m.run(filepath.Join(m.legatus, "bin", p), "go"), 0, "CENTURION_HOME="+m.legatus+"/centurion\n")
	}
	expect(t, m.run(filepath.Join(m.legatus, "bin", "centurion-explorer")), 0,
		"EXPLORER_DAEMON_COMMAND="+m.legatus+"/bin/centuriond\n", "EXPLORER_CENTURION="+m.legatus+"/bin/centurion\n")

	// planar finds the install's page, and the page its planar and forma.
	bin := m.legatus + "/bin/"
	expect(t, m.lgs("planar", "explorer", "--port", "0"), 0, "PLANAR_INSTALLED_EXPLORER="+bin+"planar-explorer\n", "arg=[explorer]\narg=[--port]\narg=[0]\n")
	expect(t, m.run(bin+"planar-explorer", "--no-open"), 0, "PLANAR_HOME="+m.legatus+"/planar\n",
		"PLANAR_EXPLORER_PLANAR="+bin+"planar\n", "PLANAR_EXPLORER_FORMA="+bin+"forma\n", "arg=[--no-open]\n")

	// What the person has set wins.
	m.env = append(m.env, "FORMA_HOME=/their forma", "EXPLORER_DAEMON_COMMAND=/their/centuriond", "EXPLORER_CENTURION=/their/centurion", "PLANAR_EXPLORER=/their/page",
		"PLANAR_EXPLORER_PLANAR=/their/planar", "PLANAR_EXPLORER_FORMA=/their/forma")
	expect(t, m.lgs("planar", "go"), 0, "PLANAR_EXPLORER=/their/page\n")
	expect(t, m.run(filepath.Join(m.legatus, "bin", "planar-explorer")), 0, "PLANAR_EXPLORER_PLANAR=/their/planar\n", "PLANAR_EXPLORER_FORMA=/their/forma\n")
	expect(t, m.lgs("forma", "go"), 0, "FORMA_HOME=/their forma\n")
	expect(t, m.run(filepath.Join(m.legatus, "bin", "centurion-explorer")), 0, "EXPLORER_DAEMON_COMMAND=/their/centuriond\n", "EXPLORER_CENTURION=/their/centurion\n")
}

// A home reached through a link is the same install however it is named.
func TestAHomeBehindALink(t *testing.T) {
	m := newMachine(t)
	link := filepath.Join(m.dir, "link")
	if err := os.Symlink(m.user, link); err != nil {
		t.Fatal(err)
	}
	m.env[0] = "HOME=" + link
	m.installed()
	expect(t, m.lgs("check"), 0, "the install is sound")
	expect(t, m.run(filepath.Join(link, ".legatus", "bin", "lgs"), "check"), 0, "the install is sound")
	expect(t, m.lgs("update"), 0)
	expect(t, m.lgs("forma", "go"), 0, "FORMA_HOME="+link+"/.legatus/forma\n")
}

func TestAHomeWithOddCharacters(t *testing.T) {
	m := newMachine(t)
	m.legatus = filepath.Join(m.user, `my "legatus" $HOME 'x'`)
	m.env = append(m.env, "LEGATUS_HOME="+m.legatus)
	m.installed()
	expect(t, m.lgs("planar", "go"), 0, "PLANAR_HOME="+m.legatus+"/planar\n")
	expect(t, m.lgs("check"), 0, "the install is sound")
}

func TestAToolGetsEverythingUnchanged(t *testing.T) {
	m := newMachine(t)
	c := fake.Standard("1")
	c["forma"]["bin/forma"] = `#!/bin/sh
case "${1:-}" in
raw) printf '%s\0' "$@"; cat; echo to-stderr >&2; exit 7 ;;
pid) echo $$ ;;
wait) trap 'exit 42' TERM; echo ready; while :; do sleep 0.05; done ;;
*) echo "forma 1" ;;
esac
`
	m.publish("1", c)
	expect(t, m.bootstrap("--from-dir", m.release), 0)
	lgs := filepath.Join(m.legatus, "bin", "lgs")

	args := []string{"raw", "", "two words", "line\nbreak", "\xff\xfe", "--help", "--version", "--", "-h", "install", "$HOME", "*"}
	cmd := m.command(lgs, append([]string{"forma"}, args...)...)
	cmd.Stdin = strings.NewReader("from stdin")
	r := finish(t, cmd)
	if want := strings.Join(args, "\x00") + "\x00from stdin"; r.out != want || r.err != "to-stderr\n" || r.code != 7 {
		t.Fatalf("%q %q %d", r.out, r.err, r.code)
	}

	// No process stays between: the tool has lgs's process ID and gets its
	// signals.
	cmd = m.command(lgs, "forma", "pid")
	r = finish(t, cmd)
	if r.out != strconv.Itoa(cmd.Process.Pid)+"\n" {
		t.Fatalf("pid %q, lgs was %d", r.out, cmd.Process.Pid)
	}
	cmd = m.command(lgs, "forma", "wait")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("%q %v", line, err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 42 {
		t.Fatalf("exit %d, want 42", code)
	}
}

func TestWithoutAnInstall(t *testing.T) {
	m := newMachine(t)
	lgs := filepath.Join(m.dir, "lgs")
	if err := os.WriteFile(lgs, programs["1"], 0o755); err != nil {
		t.Fatal(err)
	}
	expect(t, m.run(lgs, "planar", "list"), 127, "planar is not installed", "lgs install")

	// A link to lgs named for the tool is not the tool.
	if err := os.Symlink(lgs, filepath.Join(m.tools, "forma")); err != nil {
		t.Fatal(err)
	}
	expect(t, m.run(lgs, "forma"), 127, "forma is not installed")

	if err := os.WriteFile(filepath.Join(m.tools, "planar"), []byte(fake.Script("planar", "path")), 0o755); err != nil {
		t.Fatal(err)
	}
	expect(t, m.run(lgs, "planar", "list"), 0, "release=path", "arg=[list]", "PLANAR_HOME=\n")
}

func TestUpdateReplacesLgsFirst(t *testing.T) {
	m := newMachine(t).installed()
	m.publish("2", fake.Standard("2"))
	expect(t, m.lgs("check"), 0, "release 2 is available", "the install is sound")
	expect(t, m.lgs("--version"), 0, "lgs 1")

	expect(t, m.lgs("update"), 0, "replaced lgs", "moved from release 1 to 2", "planar: 1 -> 2")
	expect(t, m.lgs("--version"), 0, "lgs 2")
	expect(t, m.lgs("forma", "go"), 0, "release=2")
	expect(t, m.lgs("check"), 0, "release 2 is up to date", "the install is sound")

	// Back to the release before, by name.
	m.publish("1", fake.Standard("1"))
	expect(t, m.lgs("update", "--release", "1"), 0, "moved from release 2 to 1")
	expect(t, m.lgs("--version"), 0, "lgs 1")
	expect(t, m.lgs("check"), 0, "the install is sound")
}

func TestAFailedUpdateLeavesTheInstall(t *testing.T) {
	m := newMachine(t).installed()
	m.publish("2", fake.Standard("2"))
	if err := os.WriteFile(filepath.Join(m.release, "forma-2-"+platform+".tar.gz"), []byte("cut"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("update"), 1, "checksum mismatch")
	expect(t, m.lgs("forma", "go"), 0, "release=1")
	// Only lgs was replaced, so check says what it did not look at.
	expect(t, m.lgs("check"), 0, "release 1 is installed", "what could be checked is in order")
}

func TestCheckTellsBrokenFromFine(t *testing.T) {
	m := newMachine(t).installed()
	if err := os.Remove(filepath.Join(m.legatus, "bin", "planar")); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("check"), 1, "broken:", "bin/planar is missing")
	expect(t, m.lgs("planar"), 1, "lgs install")
	expect(t, m.lgs("install", "--from-dir", m.release), 0)
	expect(t, m.lgs("check"), 0)
	if err := os.RemoveAll(m.release); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("check"), 0, "could not check for another release", "the install is sound")
}

func TestModifyPathAddsOneLine(t *testing.T) {
	m := newMachine(t)
	m.publish("1", fake.Standard("1"))
	for range 2 {
		expect(t, m.bootstrap("--from-dir", m.release, "--modify-path"), 0)
	}
	rc, err := os.ReadFile(filepath.Join(m.user, ".zshrc"))
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("export PATH=\"%s/bin:$PATH\"", m.legatus)
	if strings.Count(string(rc), line) != 1 {
		t.Fatalf(".zshrc:\n%s", rc)
	}
}

func TestUninstall(t *testing.T) {
	m := newMachine(t).installed()
	data := filepath.Join(m.legatus, "planar", "ledger.db")
	if err := os.WriteFile(data, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, m.lgs("uninstall"), 0, "kept the data")
	for _, p := range []string{"bin", "current", "versions", "share", "manifest.json", ".lock"} {
		if _, err := os.Lstat(filepath.Join(m.legatus, p)); err == nil {
			t.Errorf("%s was left", p)
		}
	}
	for _, p := range []string{data, filepath.Join(m.legatus, "centurion", "config.toml")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

func TestBootstrapRefusesAProgramItCannotVerify(t *testing.T) {
	for _, tc := range []struct{ name, sums, err string }{
		{"wrong checksum", fake.Sum([]byte("other")) + "  %s\n", "checksum mismatch"},
		{"no checksum", fake.Sum([]byte("other")) + "  else%.0s\n", "lists no"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMachine(t)
			m.publish("1", fake.Standard("1"))
			sums := fmt.Sprintf(tc.sums, "lgs-"+platform)
			if err := os.WriteFile(filepath.Join(m.release, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
				t.Fatal(err)
			}
			expect(t, m.bootstrap("--from-dir", m.release), 1, tc.err)
			if _, err := os.Lstat(m.legatus); err == nil {
				t.Fatal("something was installed")
			}
		})
	}
}

func TestBootstrapDownloadsWithGh(t *testing.T) {
	m := newMachine(t)
	// The program stands in for lgs, so nothing goes to the network.
	fake.Write(t, m.release, "1", platform, fake.Standard("1"), []byte("#!/bin/sh\necho \"ran $* from $LEGATUS_REPO\"\n"))
	gh := `#!/bin/sh
echo "$*" >>"$HOME/gh.log"
[ "$1" = auth ] && exit 0
while [ $# -gt 0 ]; do
	case $1 in -p) file=$2 ;; -D) dir=$2 ;; esac
	shift
done
cp "` + m.release + `/$file" "$dir/"
`
	if err := os.WriteFile(filepath.Join(m.tools, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}
	expect(t, m.bootstrap("--release", "1"), 0, "ran install --release 1 from locusipse/legatus")
	log, err := os.ReadFile(filepath.Join(m.user, "gh.log"))
	if err != nil || !strings.Contains(string(log), "release download v1 -R locusipse/legatus -p lgs-"+platform) {
		t.Fatalf("%s %v", log, err)
	}
}
