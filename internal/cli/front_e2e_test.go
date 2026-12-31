//go:build darwin || linux

package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// The screen of a real install: it opens forma's and planar's screens and a
// waiting run, with a daemon and without one, and starts none by looking.
func TestTheScreenWithTheRealPrograms(t *testing.T) {
	w := newWorld(t, fakehost.Replies{Repair: map[string][]fakehost.Repair{"cancel_order": {{Why: "nothing cancels"}}}})
	w.expose("removal",
		[2]string{"create_order", "creates an order from a cart"},
		[2]string{"list_orders", "lists every order"},
		[2]string{"price", "prices a cart in cents"})
	term := w.start("repair")
	term.Wait("nothing replaces it")
	term.Send("q")
	term.Exit()
	id := regexp.MustCompile(`forma repair --run ([0-9a-f-]+)`).FindStringSubmatch(flat(term.Text()))[1]

	screen := w.start()
	seen(t, screen, 0, `"app"`)
	at := seen(t, screen, 0, "It is the project of the current directory.")
	screen.Send("m")
	at = seen(t, screen, at, "planar map")
	screen.Send("q")
	at = seen(t, screen, at, `"app"`)
	screen.Send("o")
	at = seen(t, screen, at, "Thread")
	screen.Send("q")
	at = seen(t, screen, at, `"app"`)
	// The daemon that served the run is still up.
	screen.Send("\t")
	seen(t, screen, at, "forma repair")
	screen.Send("q")
	if code := screen.Exit(); code != ExitOK {
		t.Fatal(code, screen.Text())
	}

	// Without one, centurion reads the runs and no daemon is started.
	// A run is unfinished, so lgs stop leaves the daemon: the test stops it.
	stop := w.cmd(w.root, filepath.Join(w.root, ".legatus", "bin", "centurion"), "serve", "stop")
	if out, err := stop.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	screen = w.start()
	seen(t, screen, 0, `"app"`)
	screen.Send("\t")
	// Forma started the run, so only the daemon says what it is.
	at = seen(t, screen, 0, "1 more unfinished run, 1 waiting for you")
	if out := w.run(w.repo, w.lgs, "ps"); !strings.Contains(out, "No services are running.") {
		t.Fatal("looking started a service:\n" + out)
	}
	screen.Send("s")
	at = seen(t, screen, at, "may call models")
	screen.Send("y")
	at = seen(t, screen, at, "forma repair")
	seen(t, screen, 0, id) // in the detail, which the list's line may cut
	screen.Send("o")
	at = seen(t, screen, at, "nothing replaces it")
	decide(screen, true, "")
	at = seen(t, screen, at, "Press Enter to return to the screen.")
	screen.Send("\r")
	seen(t, screen, at, "Nothing is under way.")
	screen.Send("q")
	if code := screen.Exit(); code != ExitOK {
		t.Fatal(code, screen.Text())
	}

	// Looking through every section, with no daemon, writes nothing.
	if out, err := w.cmd(w.root, filepath.Join(w.root, ".legatus", "bin", "centurion"), "serve", "stop").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	before := files(t, w.root)
	database := filepath.Join(w.root, ".legatus", "centurion", "data", "centurion.db")
	held := func() string {
		var all []byte
		for _, p := range []string{database, strings.TrimSuffix(database, ".db") + "-store.db"} {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, data...)
		}
		return string(all)
	}
	stood := held()
	screen = w.start()
	at = seen(t, screen, 0, "It is the project of the current directory.")
	for _, shows := range []string{"Nothing is under way.", "No services are running.", "release 1"} {
		screen.Send("\t")
		at = seen(t, screen, at, shows)
	}
	screen.Send("q")
	screen.Exit()
	after := files(t, w.root)
	for p, was := range before {
		if after[p] != was {
			t.Error("looking changed or removed", p)
		}
	}
	if held() != stood {
		t.Error("looking changed what the databases hold")
	}
	// Centurion, when it only reads, leaves an empty -wal and a -shm beside the
	// database. Nothing else may appear.
	for p, is := range after {
		_, was := before[p]
		if !was && p != database+"-shm" && (p != database+"-wal" || !strings.HasPrefix(is, "0 ")) {
			t.Error("looking made", p)
		}
	}
}

// files are the files under root, each with what says it was written.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		st, err := d.Info()
		if err == nil {
			out[p] = fmt.Sprint(st.Size(), st.ModTime().UnixNano())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
