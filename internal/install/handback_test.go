package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "github.com/locusipse/legatus/internal/fakerelease"
)

// otherLgs is release rel with an lgs of its own, as an older release has.
func otherLgs(t *testing.T, rel string) string {
	t.Helper()
	return fake.Write(t, t.TempDir(), rel, plat, schema(rel, 1), []byte("the lgs of release "+rel))
}

// handingBack is a home on release 2 that is going back to release 1, whose lgs
// is another: the restore is owed. The script stands for that lgs; `$installs`
// in it switches the home to release 1.
func handingBack(t *testing.T, script string) (fixture, *exec.Cmd) {
	t.Helper()
	f := newFixture(t)
	f.install(t, "1", schema("1", 1))
	f.run(t, 1, "a")
	one, err := os.ReadFile(f.path("manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.install(t, "2", schema("2", 2))
	f.run(t, 2, "b")
	res, err := f.installer(otherLgs(t, "1")).Install(t.Context())
	if !errors.Is(err, ErrRestart) || !res.HandBack {
		t.Fatal(res, err)
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "one.json"), string(one))
	installs := fmt.Sprintf("cp '%s' '%s'", filepath.Join(dir, "one.json"), f.path("manifest.json"))
	write(t, filepath.Join(dir, "older"), "#!/bin/sh\n"+strings.ReplaceAll(script, "$installs", installs)+"\n")
	if err := os.Chmod(filepath.Join(dir, "older"), 0o755); err != nil {
		t.Fatal(err)
	}
	return f, exec.Command(filepath.Join(dir, "older"))
}

// The lgs that installs is not yet in bin/: its own switch puts it there, so a
// hand over that fails leaves bin/lgs, which knows the database, and the same
// command goes back properly.
func TestAFailedHandOverLeavesLgs(t *testing.T) {
	f := twoReleases(t)
	before, err := os.ReadFile(f.path("bin/" + Program))
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.installer(otherLgs(t, "1")).Install(t.Context())
	if !errors.Is(err, ErrRestart) || !res.HandBack {
		t.Fatal(res, err)
	}
	if after, _ := os.ReadFile(f.path("bin/" + Program)); string(after) != string(before) {
		t.Errorf("bin/lgs is %q", after)
	}
	if got, _ := os.ReadFile(res.Program); string(got) != "the lgs of release 1" || res.Program == f.path("bin/"+Program) {
		t.Errorf("%s holds %q", res.Program, got)
	}
}

// The older lgs is told this home, which it cannot find from its own file, and
// the person is told beforehand what to do if this is cut off.
func TestTheOlderLgsIsGivenTheHome(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	f, cmd := handingBack(t, `echo "$LEGATUS_HOME" >'`+out+`'; $installs`)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LEGATUS_HOME", "")
	*f.said = nil
	in := f.installer("")
	if err := in.HandBack(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); strings.TrimSpace(string(got)) != f.home {
		t.Errorf("LEGATUS_HOME=%q, not %s", got, f.home)
	}
	if said := *f.said; len(said) == 0 || !strings.Contains(said[0], "cut off") || !strings.Contains(said[0], "lgs update") {
		t.Errorf("%q", said)
	}
	f.has(t, "a")
}

// After an older lgs has installed, only an update is run by an lgs that knows
// the database.
func TestAFailedPutAfterTheOlderLgsSaysToUpdate(t *testing.T) {
	f, cmd := handingBack(t, `$installs`)
	copies, err := filepath.Glob(f.path(copiesDir + "/*/" + engineCopy))
	if err != nil || len(copies) != 1 {
		t.Fatal(copies, err)
	}
	if err := os.Chmod(copies[0], 0); err != nil {
		t.Fatal(err)
	}
	err = f.installer("").HandBack(t.Context(), cmd)
	if err == nil || !strings.Contains(err.Error(), "lgs update") || strings.Contains(err.Error(), "lgs install") {
		t.Error(err)
	}
	f.has(t, "a b")
}

// TestHandBackHelper is the process of the next test that waits for the older
// lgs.
func TestHandBackHelper(t *testing.T) {
	home := os.Getenv("HAND_BACK_HOME")
	if home == "" {
		return
	}
	in := &Installer{Home: home, Platform: plat, Log: t.Logf}
	if os.Getenv("HAND_BACK_SAYS") == "stderr" {
		in.Log = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	}
	if err := in.HandBack(context.Background(), exec.Command(os.Getenv("HAND_BACK_PROGRAM"))); err != nil {
		t.Log(err)
	}
}

// A terminal sends a signal to both lgs. The one that waits ends by it only
// once the database is as the installed release is to have it.
func TestASignalWhileHandedOverDoesNotLeaveTheDatabase(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM} {
		for name, c := range map[string]struct{ trap, want string }{
			"the older installs all the same": {"trap '' INT HUP TERM; ", "a"},
			"the older stops":                 {"", "a b"},
		} {
			t.Run(strconv.Itoa(int(sig))+" "+name, func(t *testing.T) {
				dir := t.TempDir()
				started, carryOn := filepath.Join(dir, "started"), filepath.Join(dir, "go")
				f, cmd := handingBack(t, c.trap+"touch '"+started+"'\nwhile [ ! -e '"+carryOn+"' ]; do sleep 0.1; done\n$installs")
				helper := exec.Command(os.Args[0], "-test.run=^TestHandBackHelper$", "-test.v")
				helper.Env = append(os.Environ(), "HAND_BACK_HOME="+f.home, "HAND_BACK_PROGRAM="+cmd.Path)
				// A group of its own, so that only what this test started is
				// signalled.
				helper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				var out strings.Builder
				helper.Stdout, helper.Stderr = &out, &out
				if err := helper.Start(); err != nil {
					t.Fatal(err)
				}
				ended := make(chan error, 1)
				go func() { ended <- helper.Wait() }()
				t.Cleanup(func() { write(t, carryOn, "") })
				for i := 0; !isFile(started); i++ {
					if i > 300 {
						t.Fatal("the older lgs did not start: ", out.String())
					}
					time.Sleep(100 * time.Millisecond)
				}
				if err := syscall.Kill(-helper.Process.Pid, sig); err != nil {
					t.Fatal(err)
				}
				time.Sleep(500 * time.Millisecond)
				write(t, carryOn, "")
				var err error
				select {
				case err = <-ended:
				case <-time.After(time.Minute):
					_ = syscall.Kill(-helper.Process.Pid, syscall.SIGKILL)
					t.Fatal("did not end")
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != sig {
					t.Errorf("ended with %v, not by %v\n%s", err, sig, out.String())
				}
				f.has(t, c.want)
				if _, err := os.Stat(f.path(copiesDir + "/" + restoreName)); err == nil {
					t.Error("the journal stays\n", out.String())
				}
			})
		}
	}
}

// With the output in a pipe, Ctrl-C ends the reader too, and the next line
// written to it must not end lgs before the database is put back.
func TestAClosedPipeDoesNotStopThePut(t *testing.T) {
	dir := t.TempDir()
	started, carryOn := filepath.Join(dir, "started"), filepath.Join(dir, "go")
	f, cmd := handingBack(t, "trap '' INT HUP TERM PIPE; touch '"+started+"'\nwhile [ ! -e '"+carryOn+"' ]; do sleep 0.1; done\n$installs")
	write(t, f.path(olderName), "stands for the older lgs")
	read, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(os.Args[0], "-test.run=^TestHandBackHelper$")
	helper.Env = append(os.Environ(), "HAND_BACK_HOME="+f.home, "HAND_BACK_PROGRAM="+cmd.Path, "HAND_BACK_SAYS=stderr")
	helper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	helper.Stderr = output
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	output.Close()
	ended := make(chan error, 1)
	go func() { ended <- helper.Wait() }()
	t.Cleanup(func() { write(t, carryOn, "") })
	for i := 0; !isFile(started); i++ {
		if i > 300 {
			t.Fatal("the older lgs did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	read.Close()
	if err := syscall.Kill(-helper.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	write(t, carryOn, "")
	select {
	case err = <-ended:
	case <-time.After(time.Minute):
		_ = syscall.Kill(-helper.Process.Pid, syscall.SIGKILL)
		t.Fatal("did not end")
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
		t.Errorf("ended with %v, not by the interrupt", err)
	}
	f.has(t, "a")
	if _, err := os.Stat(f.path(olderName)); err == nil {
		t.Error("the older lgs stays after the signal")
	}
}
