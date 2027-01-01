package install

import (
	"errors"
	"os"
	"strings"
	"testing"

	fake "github.com/locusipse/legatus/internal/fakerelease"
	"github.com/locusipse/legatus/internal/manifest"
)

// atWorkRelease is release 1 with a daemon that says it is at work, while the
// lock of the database is held.
func atWorkRelease() fake.Components {
	c := full("1")
	c["centurion"]["bin/centurion"] = strings.Replace(c["centurion"]["bin/centurion"], "#!/bin/sh\n", `#!/bin/sh
case "$*" in
"--daemon join --json serve status") echo '{"served":true,"daemon":{"pid":1,"mode":"on_demand","reason":"armed_timer","holds":[]}}'; exit 0 ;;
esac
`, 1)
	return c
}

// A daemon at work refuses an update before anything is downloaded, also when an
// lgs from before this has put the new one in bin/ already.
func TestADaemonAtWorkRefusesBeforeTheDownloads(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		f := newFixture(t)
		f.install(t, "1", atWorkRelease())
		f.run(t, 1, "a")
		held(t, f.path(engine+".serve.lock"))
		before := f.files(t)
		next := full("2")
		dir := fake.Write(t, t.TempDir(), "2", plat, next, []byte("program v2"))
		if restarted {
			write(t, f.path("bin/lgs"), "program v2")
			m, _ := manifest.Read(f.home)
			m.ProgramSHA256 = fake.Sum([]byte("program v2"))
			if err := manifest.Write(f.home, m); err != nil {
				t.Fatal(err)
			}
			write(t, f.self, "program v2")
		}
		in := f.installer(dir)
		in.Restarted, in.GoOn = restarted, true
		*f.said = nil
		_, err := in.Install(t.Context())
		if errors.Is(err, ErrRestart) || err == nil {
			t.Fatal(restarted, err)
		}
		for _, want := range []string{"release 2 was not installed", "busy (armed_timer)", "lost and still paid", "nothing was changed"} {
			wantError(t, err, want)
		}
		// The line an older lgs printed, "replaced lgs", is taken back.
		if restarted != strings.Contains(err.Error(), "the old lgs is back") {
			t.Error(restarted, err)
		}
		if strings.Contains(err.Error(), "but lgs itself") {
			t.Error(err)
		}
		if said := strings.Join(*f.said, "\n"); strings.Contains(said, "downloading") {
			t.Error(said)
		}
		// What an older lgs changed is put back, so the home is as it was.
		if after := f.files(t); after != before {
			t.Errorf("changed:\n%s\nwas:\n%s", after, before)
		}
	}
}

// A daemon that a client holds says who that may be, and how to let it go.
func TestAHeldDaemonSaysWhoMayHoldIt(t *testing.T) {
	f := newFixture(t)
	c := atWorkRelease()
	c["centurion"]["bin/centurion"] = strings.Replace(c["centurion"]["bin/centurion"], `"holds":[]`, `"holds":[{}]`, 1)
	f.install(t, "1", c)
	f.run(t, 1, "a")
	held(t, f.path(engine+".serve.lock"))
	in := f.installer(fake.Write(t, t.TempDir(), "2", plat, full("2"), []byte("program v2")))
	_, err := in.Install(t.Context())
	for _, want := range []string{"held by 1 client(s)", "'lgs repair'", "'lgs catch-up'", "waits at a question", "Ctrl-C there keeps the run"} {
		wantError(t, err, want)
	}
}

// An update that stopped after lgs replaced itself leaves another lgs than the
// tools' release. check says that, judges nothing by that lgs's rules, says what
// it did not check, and names the step.
func TestCheckAfterAnUpdateThatOnlyReplacedLgs(t *testing.T) {
	f := newFixture(t)
	f.install(t, "1", atWorkRelease())
	f.run(t, 1, "a")
	dir := fake.Write(t, t.TempDir(), "2", plat, full("2"), []byte("program v2"))
	if _, err := f.installer(dir).Install(t.Context()); !errors.Is(err, ErrRestart) {
		t.Fatal(err)
	}
	// What the old release wrote is not what the new lgs would write or ask of it.
	write(t, f.path("bin/forma"), "#!/bin/sh\n# as release 1 wrote it\n")
	write(t, f.path("centurion/config.toml"), DefaultConfig)
	t.Setenv("FAKE_NO_DIGEST", "1")

	before := f.files(t)
	r, said := f.check(t, dir)
	if len(r.Problems) != 0 || !r.Unfinished {
		t.Fatal(r.Problems, r.Unfinished)
	}
	if after := f.files(t); after != before {
		t.Error("check changed the home")
	}
	for _, want := range []string{"another lgs is in place", "still those of release 1",
		"The launchers, workflow tables and grants were not checked", "'lgs update'"} {
		if !strings.Contains(said, want) {
			t.Error(want, "is not said:\n"+said)
		}
	}
	if strings.Contains(said, "Nothing is broken") {
		t.Error(said)
	}

	// A file of the release that changed is still broken.
	if err := os.Remove(f.path("bin/forma")); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.check(t, dir); len(r.Problems) != 1 {
		t.Error(r.Problems)
	}
}

// A store that belongs to a database elsewhere, as after a copy, keeps the
// daemon from starting. Centurion says so when it lists a run's gates, with no
// daemon, and check passes it on.
func TestCheckSeesAStoreThatBelongsElsewhere(t *testing.T) {
	const warning = "warning: the store belongs to the engine database /old/centurion.db, not /new/centurion.db"
	f := newFixture(t)
	c := full("1")
	c["centurion"]["bin/centurion"] = strings.Replace(c["centurion"]["bin/centurion"], "#!/bin/sh\n", `#!/bin/sh
case "$*" in
"--daemon never gate list "*) [ -z "${FAKE_STORE_ELSEWHERE:-}" ] || echo '`+warning+`' >&2; echo "error: workflow run not found" >&2; exit 1 ;;
esac
`, 1)
	f.install(t, "1", c)
	f.run(t, 1, "a")
	write(t, f.path("centurion/data/centurion-store.db"), "a store")
	dir := releaseDir(t, "1", c)
	if r, _ := f.check(t, dir); len(r.Problems) != 0 {
		t.Fatal(r.Problems)
	}
	t.Setenv("FAKE_STORE_ELSEWHERE", "1")
	r, _ := f.check(t, dir)
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "daemon cannot start") ||
		!strings.Contains(r.Problems[0], "not /new/centurion.db") || !strings.Contains(r.Problems[0], "'lgs install' does not mend this") {
		t.Fatal(r.Problems)
	}
	// The failure does not then send the reader to 'lgs install'.
	if said := r.Broken().Error(); strings.Contains(said, "writes it again") {
		t.Error(said)
	}
}
