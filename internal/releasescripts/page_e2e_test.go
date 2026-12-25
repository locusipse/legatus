package releasescripts_test

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// Planar Explorer built by the release script, installed with a built planar
// and a forma with its viewer, and run with nothing else on PATH. Centurion is
// a stand-in. LGTS_E2E_PAGE is a checkout of planar-explorer, which is copied;
// Node.js is the one on PATH, in place of the pinned download.
func TestPlanarExplorerInAnInstall(t *testing.T) {
	page, planar, forma := os.Getenv("LGTS_E2E_PAGE"), os.Getenv("LGTS_E2E_PLANAR"), os.Getenv("LGTS_E2E_FORMA")
	if page == "" || planar == "" || forma == "" {
		t.Skip("LGTS_E2E_PAGE, LGTS_E2E_PLANAR and LGTS_E2E_FORMA name no real programs")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	r := newRepo(t)
	lgts := filepath.Join(r.root, "lgts")
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-X main.version=2027.1.0", "-o", lgts, "../../cmd/lgts")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	r.archives([]byte(read(t, lgts)))
	for c, program := range map[string]string{"planar": planar, "forma": forma} {
		write(t, filepath.Join(r.dist, c+"-"+versions[c]+"-"+host()+".tar.gz"),
			string(fake.Archive(t, map[string]string{"bin/" + c: read(t, program)})))
	}
	src := filepath.Join(r.root, "page")
	if err := os.CopyFS(src, os.DirFS(page)); err != nil {
		t.Fatal(err)
	}
	r.pinNode(host(), "#!/bin/sh\nexec '"+node+"' \"$@\"\n")
	bare := slices.Clone(r.env)
	r.env = append(r.env, "PATH="+r.bin+":"+filepath.Dir(node)+":/usr/bin:/bin", "npm_config_cache="+filepath.Join(r.root, "npm"))
	r.script("build-planar-explorer.sh", src, versions["planar-explorer"], r.dist, host())
	r.env = bare
	r.script("manifest.sh", "2027.1.0", r.dist)

	// A short home, so that the viewers' sockets fit.
	short, err := os.MkdirTemp("/tmp", "lg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	home := filepath.Join(short, "h")
	env := append(slices.Clone(r.env), "PATH=/usr/bin:/bin", "LEGATUS_HOME="+home, "SHELL=/bin/sh",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	if out, err := run(t, r.root, env, "sh", filepath.Join(r.dist, "install.sh"), "--from-dir", r.dist); err != nil {
		t.Fatal(out, err)
	}
	program := filepath.Join(home, "bin", "lgts")
	person := func(env []string, args ...string) string {
		t.Helper()
		out, err := run(t, r.root, env, program, args...)
		if err != nil {
			t.Fatal(args, err, out)
		}
		return out
	}
	person(env, "check")

	code := filepath.Join(r.root, "game")
	r.git(r.root, "init", "-q", "-b", "main", code)
	// Forma looks for planar on PATH, to tell it of the project.
	person(append(slices.Clone(env), "PATH="+filepath.Join(home, "bin")+":/usr/bin:/bin"), "forma", "project", "new", "-name", "Game", code)
	var projects []struct{ Folder string }
	if err := json.Unmarshal([]byte(person(env, "forma", "project", "list", "--json")), &projects); err != nil || len(projects) != 1 {
		t.Fatal(projects, err)
	}

	// Each runs until it is stopped, by lgts or by this test.
	start := func(said *regexp.Regexp, args ...string) (*exec.Cmd, string, chan error) {
		t.Helper()
		cmd := exec.Command(program, args...)
		cmd.Dir, cmd.Env = r.root, env
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done, address := make(chan error, 1), make(chan string, 1)
		go func() {
			lines := bufio.NewScanner(out)
			for lines.Scan() {
				if m := said.FindStringSubmatch(lines.Text()); m != nil {
					address <- m[1]
				}
			}
			done <- cmd.Wait()
		}()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		select {
		case url := <-address:
			return cmd, url, done
		case err := <-done:
			t.Fatal(args, "ended:", err)
		case <-time.After(time.Minute):
			t.Fatal(args, "did not serve")
		}
		return nil, "", nil
	}
	ended := func(done chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("still running")
		}
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(url string) (int, string) {
		res, err := client.Get(url)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	formaSaid := regexp.MustCompile(`^forma: serving at (http://\S+/)`)

	viewer, viewerURL, viewerDone := start(formaSaid, "forma", "explorer", "-no-open", "-port", "0", projects[0].Folder)
	if code, body := get(viewerURL); code != 200 {
		t.Fatal(code, body)
	}
	if err := viewer.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	ended(viewerDone)

	_, served, servedDone := start(formaSaid, "forma", "serve", "-port", "0", projects[0].Folder)
	explorer, url, done := start(regexp.MustCompile(`^planar-explorer: serving at (http://\S+/)`), "planar", "explorer", "--port", "0", "--no-open")
	if code, body := get(url); code != 200 {
		t.Fatal(code, body)
	}
	code200, body := get(url + "api/map")
	var shown struct {
		Projects []struct{ ID, Name string }
	}
	if err := json.Unmarshal([]byte(body), &shown); err != nil || code200 != 200 || len(shown.Projects) != 1 || shown.Projects[0].Name != "Game" {
		t.Fatal(code200, body, err)
	}
	req, err := http.NewRequest("POST", url+"api/open", strings.NewReader(`{"project":"`+shown.Projects[0].ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", strings.TrimSuffix(url, "/"))
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var opened struct{ URL string }
	err = json.NewDecoder(res.Body).Decode(&opened)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res.StatusCode, err)
	}
	if code, body := get(opened.URL); code != 200 {
		t.Fatal(code, body)
	}

	list := person(env, "ps")
	for _, want := range []string{"Planar Explorer", strconv.Itoa(explorer.Process.Pid), url, "Forma viewer"} {
		if !strings.Contains(list, want) {
			t.Fatalf("no %q in\n%s", want, list)
		}
	}
	if out := person(env, "stop", "planar"); !strings.Contains(out, "Stopped Planar Explorer") {
		t.Fatal(out)
	}
	ended(done)
	for _, gone := range []string{url, opened.URL} {
		if code, _ := get(gone); code != 0 {
			t.Fatal("still answers:", gone)
		}
	}
	if code, body := get(served); code != 200 {
		t.Fatal("forma serve was stopped too:", code, body)
	}
	person(env, "stop", "forma")
	ended(servedDone)
	if left, err := fs.Glob(os.DirFS(home), "run/*.sock"); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}
