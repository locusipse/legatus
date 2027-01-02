// Package cli is lgs's command line: it declares the commands, runs them and
// maps the outcome to an exit code.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	etcli "github.com/locusipse/etcli-go"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/fetch"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/install"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/migrate"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/standin"
	"github.com/locusipse/legatus/internal/tool"
)

// Exit codes. A command passed to a tool exits with the tool's own.
const (
	ExitOK      = 0   // done
	ExitFailed  = 1   // failed, or check found the install broken
	ExitUsage   = 2   // bad arguments
	ExitLocked  = 3   // another run holds the home's lock
	ExitNoTool  = 127 // the tool is not installed and not on PATH
	defaultRepo = "locusipse/legatus"
)

// repoEnv names another repository to read releases from.
const repoEnv = "LEGATUS_REPO"

// noSelfUpdate is set when lgs runs the copy it has just put in bin/, so
// that copy does not try again.
const (
	noSelfUpdate = "LGS_NO_SELF_UPDATE"
	// toolsChecked names the release for which the check of the installed
	// workflows was decided, to the lgs that is run in this one's place.
	toolsChecked = "LGS_TOOLS_CHECKED"
	goOnName     = "--go-on"
	// databaseByCaller tells an lgs that the one running it sees to
	// Centurion's database.
	databaseByCaller = "LGS_DATABASE_BY_CALLER"
)

var errHandedBack = errors.New("installed by the older lgs")

var errUsage = errors.New("bad argument")

type app struct {
	args           []string
	version        string
	stdout, stderr io.Writer
}

type installArgs struct {
	Release           *string
	FromDir           *string
	ModifyPath        bool
	CopyFromCenturion bool
	Fresh             bool
	GoOn              bool
}

type stopArgs struct{ Tool *string }

type updateArgs struct {
	Release *string
	GoOn    bool
}

type noArgs struct{}

type followArgs struct {
	Run  string
	Stop bool
}

// tree is the command tree.
func (a *app) tree() etcli.Cmd {
	releaseFlag := etcli.Flag{Long: "--release", ValueName: "NAME", Desc: "Install release NAME (tag vNAME) instead of the latest"}
	goOnFlag := etcli.Flag{Long: goOnName, Kind: etcli.Bool, Default: false, Desc: "Go on also when workflows of yours would stop working or could not be checked"}
	root := etcli.Cmd{
		Name: "lgs",
		LongDesc: "lgs installs Forma, Planar and Centurion, with the web pages Planar Explorer\n" +
			"and Centurion Explorer, and passes commands to them: lgs planar explorer\n" +
			"opens Planar's page.\n" +
			"Everything is in ~/.legatus, or in the folder LEGATUS_HOME names.",
		Cmds: []etcli.Cmd{
			{
				Name: "install", Desc: "Install the tools",
				Flags: []etcli.Flag{
					releaseFlag,
					{Long: "--from-dir", ValueName: "DIR", Kind: etcli.Path, Desc: "Read the release from DIR, not GitHub"},
					{Long: "--modify-path", Kind: etcli.Bool, Default: false, Desc: "Add the programs to PATH in the shell's startup file"},
					{Long: copyFlag, Kind: etcli.Bool, Default: false, Desc: "Copy the data and settings of an install under ~/.centurion"},
					{Long: freshFlag, Kind: etcli.Bool, Default: false, Desc: "Start empty, leaving an install under ~/.centurion alone"},
					goOnFlag,
				},
				Run: etcli.Handle(a.install),
			},
			{Name: "update", Desc: "Update lgs and the tools", Flags: []etcli.Flag{releaseFlag, goOnFlag}, Run: etcli.Handle(a.update)},
			{Name: "check", Desc: "Verify the install and look for another release", Run: etcli.Handle(a.check)},
			{Name: "uninstall", Desc: "Remove the programs; keep data and settings", Run: etcli.Handle(a.uninstall)},
			{Name: "here", Desc: "Also 'lgs .': forma . in a repository, else forma project onboard"},
			{Name: "new", Desc: "forma project start: make a project of this folder from a prompt"},
			{Name: "repair", Desc: "forma repair: repair links of a project that point at nothing"},
			{Name: "catch-up", Desc: "forma catch-up: bring a project's pinned links forward"},
			{
				Name: "build", Desc: "Build the units of a project's design that are not built, review them and fix them",
				LongDesc: "lgs build builds the units of the project, or of a node of its design and what it\n" +
					"requires, that were never built or are stale. The node, or with none the whole\n" +
					"project, must be green. It plans, rehearses against stand-ins, estimates the cost and\n" +
					"asks once; before you approve that, no repository is written to and no unit is built.\n" +
					"A model is called earlier only to draft a profile, or the change of the design that\n" +
					"follows from what you decided, and you approve each.\n" +
					"How long each command may take, and which are heavy, is in the project's profile. One that\n" +
					"is missing or out of date is drafted by a model first, and you approve it.\n" +
					"Each unit is built on a new branch, forma/build-<n>; nothing is merged or pushed.\n" +
					"Eval commands run on this machine as you, with no sandbox.\n" +
					"When every unit is built, a reviewer that wrote none of it reads the branch as a whole\n" +
					"and reports findings; with nothing to build and no review, the run checks the evals and reviews.\n" +
					"A unit whose code breaks a line of its spec is patched and the branch reviewed again, at most\n" +
					"two times, inside the cost limit. The one question covers this too.\n" +
					"What the design has to say is asked in Forma, and the run ends waiting for you. After you\n" +
					"answered, run it again: a model first drafts the change of the design that follows, which\n" +
					"you accept before the build is planned.\n\n" +
					"One argument alone is a project when forma knows a project by it, and else a node of\n" +
					"the current directory's project. Run it again to come back to a build under way.",
				Flags: []etcli.Flag{
					{Long: "--max-cost", ValueName: "USD", Desc: "The most the model calls may cost, from 0.05 to 50 (default the build.max_cost setting, else 10)"},
					{Long: "--stop", Kind: etcli.Bool, Default: false, Desc: "Stop the project's build; what it committed stays on its branch"},
				},
				Positionals: []etcli.Positional{
					{Name: "node", Optional: true, Desc: "A node of the design, by name or ID (default: the whole project)"},
					{Name: "project", Optional: true, Desc: "Its name or ID (default: that of the current directory)"},
				},
				Run: etcli.Handle(a.build),
			},
			a.configCommand(),
			{
				Name: "follow", Desc: "Show work that was started, by its run ID",
				Flags:       []etcli.Flag{{Long: "--stop", Kind: etcli.Bool, Default: false, Desc: "Stop the work instead of showing it"}},
				Positionals: []etcli.Positional{{Name: "run", Desc: "The run ID"}},
				Run:         etcli.Handle(a.follow),
			},
			{Name: "ps", Desc: "List the running local services", Run: etcli.Handle(a.ps)},
			{
				Name: "stop", Desc: "Stop the viewers, open or not, and an idle daemon",
				Positionals: []etcli.Positional{{Name: "tool", Optional: true, Desc: "Stop only this tool's services", Validator: toolName}},
				Run:         etcli.Handle(a.stop),
			},
		},
	}
	// The tools' commands are listed for help. Run passes them on before the
	// command line is parsed.
	for _, t := range home.Tools {
		root.Cmds = append(root.Cmds, etcli.Cmd{Name: t.Name, Desc: "Run " + t.Name + " with everything that follows"})
	}
	return root
}

// Run runs lgs with args (without the program name) and returns its exit
// code. A command for a tool does not return unless it fails.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, version string) int {
	a := &app{args: args, stdout: stdout, stderr: stderr, version: version}
	if len(args) > 0 {
		if _, ok := home.Lookup(args[0]); ok {
			return a.pass(args[0], args[1:])
		}
	}
	// Some names are short for a command of forma, which reads its own flags.
	if len(args) > 0 && isShort(args[0]) {
		return a.short(ctx, args[0], args[1:])
	}
	// The steps of a run are not commands a person uses, so the tree does not
	// list them.
	if len(args) == 2 && args[0] == "step" {
		release, err := stepGit(args[1])
		if err != nil {
			a.say("error: %v", err)
			return ExitFailed
		}
		defer release()
		switch {
		case strings.HasPrefix(args[1], "onboard-"):
			err = a.onboardStep(ctx, args[1])
		case strings.HasPrefix(args[1], "assess-"):
			err = a.assessStep(ctx, args[1])
		case args[1] == build.Worker:
			err = a.rehearsalStep(ctx)
		case strings.HasPrefix(args[1], "build-"), strings.HasPrefix(args[1], "review-"):
			err = a.buildStep(ctx, args[1])
		default:
			err = a.step(ctx, args[1], os.Stdin)
		}
		if err != nil {
			a.say("error: %v", err)
			return ExitFailed
		}
		return ExitOK
	}
	// The stand-ins of a rehearsal.
	if len(args) >= 2 && args[0] == "stand-in" {
		var err error
		switch {
		case args[1] == "claude":
			err = standin.Builder(args[2:], os.Stdin, a.stdout)
		case args[1] == "lgs" && len(args) > 2:
			err = standin.Step(args[2], args[3:], os.Stdin, a.stdout)
		default:
			err = fmt.Errorf("there is no stand-in %q", args[1])
		}
		if err != nil {
			a.say("error: %v", err)
			return ExitFailed
		}
		return ExitOK
	}
	// lgs alone, on a terminal, is the screen. Elsewhere it is help.
	if len(args) == 0 && onTerminal(stdout) {
		return a.front(ctx)
	}
	return etcli.Run(ctx, a.tree(), etcli.Options{
		Args:           append([]string{"lgs"}, args...),
		Stdout:         stdout,
		Stderr:         stderr,
		Version:        "lgs " + version,
		OnHandlerError: func(err error, w io.Writer) (int, bool) { return a.ended(err, w), true },
	})
}

// ended words the error a command ended with, and returns the exit code.
func (a *app) ended(err error, w io.Writer) int {
	if err == nil {
		return ExitOK
	}
	var code exited
	if errors.As(err, &code) {
		return int(code)
	}
	fmt.Fprintf(w, "lgs: error: %v\n", err)
	var work *run.Error
	switch {
	case errors.As(err, &work):
		return work.Code
	case errors.Is(err, errUsage):
		return ExitUsage
	case errors.Is(err, install.ErrLocked):
		return ExitLocked
	}
	return ExitFailed
}

func (a *app) say(format string, args ...any) {
	// What the installer says of lgs itself starts with its name already.
	fmt.Fprintf(a.stderr, "lgs: %s\n", strings.TrimPrefix(fmt.Sprintf(format, args...), "lgs: "))
}

func (a *app) pass(name string, args []string) int {
	self, dir, err := locate()
	var program string
	if err == nil {
		program, err = route.Find(dir, self, name)
	}
	if err == nil {
		err = route.Exec(program, name, args)
	}
	a.say("error: %v", err)
	if errors.Is(err, route.ErrNotFound) {
		return ExitNoTool
	}
	return ExitFailed
}

// locate returns the running program and the Legatus home.
func locate() (self, dir string, err error) {
	self, err = os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "", "", fmt.Errorf("find the running program: %w", err)
	}
	dir, err = home.Dir(self)
	return self, dir, err
}

func (a *app) installer() (*install.Installer, error) {
	self, dir, err := locate()
	if err != nil {
		return nil, err
	}
	platform, err := hostPlatform()
	if err != nil {
		return nil, err
	}
	// A record that cannot be read stops nothing: update and check say it.
	moved, unrecorded := migrate.Moved(dir)
	from, _ := migrate.MovedFrom(dir)
	found, unread, _ := migrate.Found(dir) // fails only on the record
	return &install.Installer{Home: dir, Platform: platform, Self: self, Log: a.say, Moved: moved, MovedFrom: from,
		Found: found, Unread: unread, Unrecorded: unrecorded}, nil
}

func (a *app) install(ctx context.Context, args *installArgs) error {
	in, err := a.installer()
	if err != nil {
		return err
	}
	fromDir := ""
	if args.FromDir != nil {
		fromDir = *args.FromDir
		if fromDir == "" {
			return fmt.Errorf("%w: --from-dir needs a folder", errUsage)
		}
	}
	// An installed home keeps its source unless another is named.
	recorded := ""
	if m, err := manifest.Read(in.Home); err == nil {
		recorded = m.Source
	}
	src, repo, err := source(ctx, fromDir, recorded)
	if err != nil {
		return err
	}
	in.Source, in.Repo = src, repo
	a.mayGoOn(in, args.GoOn)
	if err := a.oldInstall(in, args.CopyFromCenturion, args.Fresh); err != nil {
		return err
	}
	had := pluginVersion(in.Home)
	res, err := a.apply(ctx, in, args.Release)
	if errors.Is(err, errHandedBack) {
		return nil
	}
	if err != nil {
		return err
	}
	a.pathHint(in.Home, args.ModifyPath)
	a.pluginHint(in.Home, had)
	if res.Before == "" {
		a.linkHint(in.Home)
	}
	for _, n := range settingNotices(in.Home) {
		a.say("%s", n)
	}
	a.daemonHint(ctx)
	a.close(res)
	a.untold(in.Home)
	return nil
}

// close says what an install leaves for the end.
func (a *app) close(res install.Result) {
	for _, line := range res.Closing {
		a.say("%s", line)
	}
}

// mayGoOn gives an install what decides whether it goes on past the check of
// the installed workflows: --go-on, or a person at the terminal.
func (a *app) mayGoOn(in *install.Installer, goOn bool) {
	in.GoOn = goOn || os.Getenv(install.GoOnEnv) == "1"
	if !onTerminal(a.stdout) {
		return
	}
	// --go-on answers the check of the workflows and not this.
	in.KeepRuns = func(ctx context.Context) bool {
		return a.yes(ctx, "keep these runs, and join the store?")
	}
	in.Ask = func(ctx context.Context, does string) bool {
		if does != "" {
			does += " "
		}
		return a.yes(ctx, "go on all the same? "+does)
	}
}

// yes asks a person at the terminal. Only a line of y or yes, typed in answer,
// is a yes.
func (a *app) yes(ctx context.Context, question string) bool {
	if !strings.HasSuffix(question, " ") {
		question += " "
	}
	// What was typed before the question does not answer it.
	if err := tool.FlushInput(os.Stdin.Fd()); err != nil {
		fmt.Fprintf(a.stderr, "lgs: %sThis counts as no, as what was typed before the question could not be thrown away (%v). "+
			"Run this again in another terminal.\n", question, err)
		return false
	}
	fmt.Fprintf(a.stderr, "lgs: %s[y/N] ", question)
	answered := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			line = ""
		}
		answered <- strings.TrimSpace(line)
	}()
	select {
	case answer := <-answered:
		return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
	case <-ctx.Done():
		fmt.Fprintln(a.stderr)
		return false
	}
}

// daemonHint says that a daemon of an earlier release is still running: an
// install stops none.
func (a *app) daemonHint(ctx context.Context) {
	c, err := a.work()
	if err != nil {
		return
	}
	var stale *run.Error
	if errors.As(c.Stale(ctx), &stale) {
		a.say("%s", strings.TrimSuffix(stale.Message, ", then run this again"))
	}
}

func (a *app) update(ctx context.Context, args *updateArgs) error {
	in, err := a.installer()
	if err != nil {
		return err
	}
	m, err := manifest.Read(in.Home)
	if errors.Is(err, manifest.ErrNotInstalled) {
		return fmt.Errorf("%w; run 'lgs install'", err)
	}
	if err != nil {
		return err
	}
	if in.Source, in.Repo, err = source(ctx, "", m.Source); err != nil {
		return err
	}
	had := pluginVersion(in.Home)
	a.mayGoOn(in, args.GoOn)
	res, err := a.apply(ctx, in, args.Release)
	if errors.Is(err, errHandedBack) {
		return nil
	} else if err != nil {
		return err
	}
	a.pathHint(in.Home, false)
	a.pluginHint(in.Home, had)
	a.daemonHint(ctx)
	a.close(res)
	a.untold(in.Home)
	return nil
}

// apply installs the release. When the release has another lgs, it puts that
// one in bin/ and replaces this process with it.
func (a *app) apply(ctx context.Context, in *install.Installer, rel *string) (install.Result, error) {
	if rel != nil {
		if *rel == "" {
			return install.Result{}, fmt.Errorf("%w: --release needs a name", errUsage)
		}
		in.Release = *rel
	}
	if d, ok := in.Source.(fetch.Dir); ok {
		if _, err := os.Stat(d.Path); err != nil {
			return install.Result{}, fmt.Errorf("the releases of this install come from %s, which cannot be read; name another folder with 'lgs install --from-dir DIR', or set %s=%s for the published ones", d.Path, repoEnv, defaultRepo)
		}
	}
	in.Restarted = os.Getenv(noSelfUpdate) != ""
	in.DatabaseByCaller = os.Getenv(databaseByCaller) != ""
	in.Checked = os.Getenv(toolsChecked)
	res, err := in.Install(ctx)
	if errors.Is(err, install.ErrRestart) {
		program := filepath.Join(in.Home, "bin", install.Program)
		if res.HandBack {
			program = res.Program
			// The older lgs runs beside this one, which puts the database back
			// once it has installed.
			// The older lgs may not know the flag.
			cmd := exec.Command(program, slices.DeleteFunc(slices.Clone(a.args), func(v string) bool { return v == goOnName })...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			cmd.Env = append(os.Environ(), noSelfUpdate+"=1", databaseByCaller+"=1")
			if err = in.HandBack(ctx, cmd); err == nil {
				// The older lgs has said what there is to say of the install.
				err = errHandedBack
			}
			return res, err
		}
		err = syscall.Exec(program, append([]string{program}, a.args...), append(os.Environ(), noSelfUpdate+"=1", toolsChecked+"="+in.Checked))
		return res, fmt.Errorf("run %s: %w", program, err)
	}
	if err != nil {
		return res, err
	}
	switch res.Before {
	case "":
		a.say("installed release %s in %s", res.Release, in.Home)
	case res.Release:
		a.say("release %s was already installed; launchers and manifest written again", res.Release)
	default:
		a.say("moved from release %s to %s", res.Before, res.Release)
	}
	return res, nil
}

func (a *app) check(ctx context.Context, _ *noArgs) error {
	in, err := a.installer()
	if err != nil {
		return err
	}
	// What check finds is its result, so it goes to stdout.
	in.Log = func(format string, args ...any) { fmt.Fprintf(a.stdout, format+"\n", args...) }
	m, err := manifest.Read(in.Home)
	if err == nil {
		if in.Source, in.Repo, err = source(ctx, "", m.Source); err != nil {
			return err
		}
	}
	report, err := in.Check(ctx)
	if err != nil {
		return err
	}
	if report.Release != "" {
		for _, n := range settingNotices(in.Home) {
			in.Log("%s", n)
		}
	}
	for _, p := range report.Problems {
		in.Log("broken: %s", p)
	}
	if len(report.Problems) > 0 {
		if report.Release == "" {
			return errors.New("there is no sound install; run 'lgs install'")
		}
		return report.Broken()
	}
	if report.Unfinished {
		in.Log("what could be checked is in order")
		return nil
	}
	in.Log("the install is sound")
	return nil
}

func (a *app) uninstall(ctx context.Context, _ *noArgs) error {
	in, err := a.installer()
	if err != nil {
		return err
	}
	return in.Uninstall(ctx)
}

// source picks where releases come from: fromDir; else the repository
// LEGATUS_REPO names; else the source recorded in manifest.json; else GitHub. Nothing about a token is stored.
func source(ctx context.Context, fromDir, recorded string) (fetch.Source, string, error) {
	if fromDir != "" {
		d, err := filepath.Abs(fromDir)
		if err != nil {
			return nil, "", err
		}
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			return nil, "", fmt.Errorf("no such directory: %s", fromDir)
		}
		return fetch.Dir{Path: d}, "", nil
	}
	repo := os.Getenv(repoEnv)
	if repo != "" {
		recorded = ""
	}
	if strings.HasPrefix(recorded, "dir:") {
		src, err := fetch.Parse(recorded, "")
		return src, "", err
	}
	if recorded != "" {
		src, err := fetch.Parse(recorded, fetch.Token(ctx))
		return src, strings.TrimPrefix(recorded, "github:"), err
	}
	if repo == "" {
		repo = defaultRepo
	}
	return fetch.GitHub{Repo: repo, Token: fetch.Token(ctx)}, repo, nil
}

func hostPlatform() (string, error) {
	arch := runtime.GOARCH
	switch arch {
	case "arm64":
	case "amd64":
		arch = "x86_64"
	default:
		return "", fmt.Errorf("unsupported architecture: %s", arch)
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		return runtime.GOOS + "-" + arch, nil
	}
	return "", fmt.Errorf("unsupported operating system: %s", runtime.GOOS)
}

func (a *app) pathHint(dir string, modify bool) {
	bin := filepath.Join(dir, "bin")
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p == bin {
			return
		}
	}
	line := fmt.Sprintf("export PATH=\"%s:$PATH\"", bin)
	if !modify {
		a.say("add %s to your PATH, for example:\n%s", bin, line)
		return
	}
	rc, err := startupFile()
	if err != nil {
		a.say("could not add %s to PATH: %v", bin, err)
		return
	}
	if data, err := os.ReadFile(rc); err == nil && strings.Contains(string(data), line) {
		return
	}
	f, err := os.OpenFile(rc, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err == nil {
		_, err = fmt.Fprintf(f, "\n# Added by lgs\n%s\n", line)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		a.say("could not add %s to PATH in %s: %v", bin, rc, err)
		return
	}
	a.say("added %s to PATH in %s; open a new shell", bin, rc)
}

func startupFile() (string, error) {
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sh := os.Getenv("SHELL")
	switch {
	case strings.HasSuffix(sh, "/zsh"):
		if z := os.Getenv("ZDOTDIR"); z != "" {
			return filepath.Join(z, ".zshrc"), nil
		}
		return filepath.Join(u, ".zshrc"), nil
	case strings.HasSuffix(sh, "/bash"):
		return filepath.Join(u, ".bashrc"), nil
	}
	return filepath.Join(u, ".profile"), nil
}

// settingNotices names the tool settings in the environment that lead away
// from the homes of the install in dir.
func settingNotices(dir string) []string {
	var out []string
	for _, t := range home.Tools {
		set, own := os.Getenv(t.Setting), filepath.Join(dir, t.Name)
		if set == "" || filepath.Clean(set) == own {
			continue
		}
		a, errA := os.Stat(set)
		b, errB := os.Stat(own)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			continue
		}
		out = append(out, fmt.Sprintf("%s is set to %s: %s uses that folder, not %s; remove the setting to use this install's",
			t.Setting, set, t.Name, own))
	}
	return out
}

// linkHint offers a link from a tool's own path for whatever starts the tool
// without its launcher. It makes none, and offers none where a path exists.
func (a *app) linkHint(dir string) {
	u, err := os.UserHomeDir()
	if err != nil {
		return
	}
	var lines []string
	for _, t := range home.Tools {
		own := filepath.Join(u, t.Default)
		if _, err := os.Lstat(own); errors.Is(err, os.ErrNotExist) {
			lines = append(lines, fmt.Sprintf("ln -s %q %q", filepath.Join(dir, t.Name), own))
		}
	}
	if len(lines) > 0 {
		a.say("the programs in %s set each tool's home. A copy of a tool started another way uses its own path;\n"+
			"to point that here too, you may run:\n%s", filepath.Join(dir, "bin"), strings.Join(lines, "\n"))
	}
}
