//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/faketerm"
	"github.com/locusipse/legatus/internal/folders"
)

// allowed puts the programs the commands of these tests name in the list, for
// the build of this install, as a person who approved them once has it: the
// tests of a build's own questions are not asked for them. A world that is to
// be asked sets asks.
func (w *world) allowed(names ...string) {
	w.t.Helper()
	if w.asks {
		return
	}
	home := filepath.Join(w.root, ".legatus")
	digests, err := folders.Digests([]byte(w.run(w.root, filepath.Join(home, "bin", "centurion"), "--json", "workflow", "digest", folders.Path(home, "legatus"))))
	if err != nil {
		w.t.Fatal(err)
	}
	of := digests[build.Workflow]
	config := filepath.Join(home, "centurion", "config.toml")
	data, err := os.ReadFile(config)
	if err != nil {
		w.t.Fatal(err)
	}
	text := string(data)
	for _, name := range names {
		// A label that is not of lgs is set once.
		if strings.Contains(text, `"test `+name+`"`) {
			continue
		}
		// As lgs finds it on the PATH of a world.
		path := "/usr/bin/" + name
		if _, err := os.Stat(path); err != nil {
			path = "/bin/" + name
		}
		if text, err = folders.SetGrant(text, folders.Grant{Kind: folders.GrantProgram, Label: "test " + name, Path: path,
			Workflow: of.At(), Digest: of.Digest, Children: of.Children}); err != nil {
			w.t.Fatal(err)
		}
	}
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// allowedThen is finished for a screen that also showed a question of what a build
// may run, whose words are Centurion's.
func allowedThen(t *testing.T, term *faketerm.Terminal, want string) {
	t.Helper()
	if code := term.Exit(); code != ExitOK || !strings.Contains(flat(term.Text()), want) {
		t.Fatalf("exit %d, want %q in\n%s", code, want, term.Text())
	}
}
