package install

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/folders"
)

// hold takes the lock a tool takes before it writes a settings file: an
// exclusive lock on the file's folder. It returns how to let go.
func hold(t *testing.T, folder string) func() {
	t.Helper()
	d, err := os.Open(folder)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return func() { d.Close() }
}

// waits runs write while the lock of folder is held, checks that it neither
// ends nor changes path, runs meanwhile, lets go and waits for write.
func waits(t *testing.T, folder, path string, write func() error, meanwhile func()) {
	t.Helper()
	before := read(t, path)
	release := hold(t, folder)
	done := make(chan error, 1)
	go func() { done <- write() }()
	select {
	case err := <-done:
		t.Fatalf("it did not wait for the lock of %s: %v", folder, err)
	case <-time.After(300 * time.Millisecond):
	}
	if got := read(t, path); got != before {
		t.Fatalf("written under another's lock:\n%s", got)
	}
	meanwhile()
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting after the lock was released")
	}
}

// setting stands for a change another program makes to the file.
const setting = "\n[pools]\nheavy = 2\n"

func add(t *testing.T, path, more string) {
	t.Helper()
	write(t, path, read(t, path)+more)
}

func TestListingFoldersWaitsForAnotherWriter(t *testing.T) {
	for name, linked := range map[string]bool{"a file": false, "a link into another folder": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := f.path("centurion/config.toml")
			file := p
			if linked {
				file = filepath.Join(t.TempDir(), "mine.toml")
				write(t, file, theirs)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(file, p); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, p, theirs)
			}
			in := f.installer(t.TempDir())
			waits(t, filepath.Dir(file), file, func() error {
				_, err := in.listFolders(map[string]bool{"forma": true}, granted{})
				return err
			}, func() { add(t, file, setting) })
			f.lists(t, "forma")
			if got := f.config(t); !strings.Contains(got, setting) {
				t.Fatalf("the change made meanwhile is lost:\n%s", got)
			}
			if st, err := os.Lstat(p); err != nil || linked != (st.Mode()&os.ModeSymlink != 0) {
				t.Fatal("the link did not stay a link", err)
			}
		})
	}
}

func TestUndoingAnInstallKeepsASettingMadeMeanwhile(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after []string // the tools listed before and by the run
	}{
		"tables added":   {nil, []string{"forma", "legatus"}},
		"tables removed": {[]string{"forma", "legatus"}, nil},
		"one of each":    {[]string{"forma"}, []string{"legatus"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := f.path("centurion/config.toml")
			write(t, p, theirs+"\n")
			in := f.installer(t.TempDir())
			list := func(tools []string) func() error {
				ships := map[string]bool{}
				for _, tool := range tools {
					ships[tool] = true
				}
				undo, err := in.listFolders(ships, granted{})
				if err != nil {
					t.Fatal(err)
				}
				return undo
			}
			list(tc.before)
			undo := list(tc.after)
			waits(t, filepath.Dir(p), p, undo, func() { add(t, p, setting) })
			f.lists(t, tc.before...)
			got := f.config(t)
			if !strings.HasPrefix(got, theirs) || !strings.Contains(got, setting) {
				t.Fatalf("undo lost what others wrote:\n%s", got)
			}
		})
	}
}

func TestUndoingAnInstallLeavesATableChangedMeanwhile(t *testing.T) {
	f := newFixture(t)
	p := f.path("centurion/config.toml")
	write(t, p, theirs+"\n")
	undo, err := f.installer(t.TempDir()).listFolders(map[string]bool{"forma": true}, granted{})
	if err != nil {
		t.Fatal(err)
	}
	changed, err := folders.Set(f.config(t), folders.WorkflowFolder, folders.Label("forma"), "/opt/mine")
	if err != nil {
		t.Fatal(err)
	}
	write(t, p, changed)
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if got := f.config(t); got != changed {
		t.Fatalf("undo changed a table the person changed:\n%s", got)
	}
}

func TestTheFirstConfigIsWrittenUnderTheLock(t *testing.T) {
	f := newFixture(t)
	p := f.path("centurion/config.toml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	release := hold(t, filepath.Dir(p))
	done := make(chan error, 1)
	go func() { done <- f.installer(t.TempDir()).makeHomes() }()
	select {
	case err := <-done:
		t.Fatal("it did not wait for the lock: ", err)
	case <-time.After(300 * time.Millisecond):
	}
	// Another program made the file while it waited.
	write(t, p, setting)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.config(t); got != setting {
		t.Fatalf("overwritten:\n%s", got)
	}
}

// heard makes what in says readable while it runs.
func heard(in *Installer) chan string {
	said := make(chan string, 16)
	in.Log = func(format string, a ...any) { said <- fmt.Sprintf(format, a...) }
	return said
}

func TestALongWaitForTheLockIsSaid(t *testing.T) {
	defer func(d time.Duration) { lockNotice = d }(lockNotice)
	lockNotice = 50 * time.Millisecond
	f := newFixture(t)
	p := f.path("centurion/config.toml")
	write(t, p, theirs)
	in := f.installer(t.TempDir())
	said := heard(in)
	release := hold(t, filepath.Dir(p))
	done := make(chan error, 1)
	go func() {
		_, err := in.listFolders(map[string]bool{"forma": true}, granted{})
		done <- err
	}()
	select {
	case got := <-said:
		if !strings.Contains(got, "waiting") || !strings.Contains(got, filepath.Dir(p)) {
			t.Error(got)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing was said while it waited")
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAShortWaitIsNotSaid(t *testing.T) {
	f := newFixture(t)
	write(t, f.path("centurion/config.toml"), theirs)
	in := f.installer(t.TempDir())
	said := heard(in)
	if _, err := in.listFolders(map[string]bool{"forma": true}, granted{}); err != nil {
		t.Fatal(err)
	}
	if len(said) != 0 {
		t.Fatal(<-said)
	}
}

func TestUndoingAnInstallSaysWhichTableItLeaves(t *testing.T) {
	const bare = "[workflow_folder.\"lgs-forma\"]\n"
	f := newFixture(t)
	p := f.path("centurion/config.toml")
	// A table with no path, which lgs gives one.
	write(t, p, bare)
	in := f.installer(t.TempDir())
	said := heard(in)
	undo, err := in.listFolders(map[string]bool{"forma": true}, granted{})
	if err != nil {
		t.Fatal(err)
	}
	add(t, p, setting)
	if err := undo(); err == nil || !strings.Contains(err.Error(), "lgs-forma") {
		t.Fatal(err)
	}
	// A table another changed since.
	write(t, p, theirs+"\n")
	undo, err = in.listFolders(map[string]bool{"forma": true}, granted{})
	if err != nil {
		t.Fatal(err)
	}
	changed, err := folders.Set(f.config(t), folders.WorkflowFolder, folders.Label("forma"), "/opt/mine")
	if err != nil {
		t.Fatal(err)
	}
	write(t, p, changed)
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-said:
		if !strings.Contains(got, "lgs-forma") {
			t.Fatal(got)
		}
	default:
		t.Fatal("the table it left is not named")
	}
}
