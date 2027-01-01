package cli

// repair, catch-up, `lgs .` and new are short names of Forma's commands: lgs
// replaces itself with forma, so what is written and the exit status are
// forma's.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/locusipse/legatus/internal/config"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

// A short is what was typed after a short name: its flags by name, without
// their dashes, the words that are no flag, and the limit --max-cost gave.
type short struct {
	given map[string]string
	words []string
	cost  float64
	help  bool
}

// refused is an argument that lgs does not take, said before anything starts.
func refused(name, format string, a ...any) error {
	return fmt.Errorf("%w: lgs %s: "+format, append([]any{errUsage, name}, a...)...)
}

// readShort reads the arguments of the short name, whose flags are those named,
// as forma does. What the old work left is carried on before forma sees them,
// so they are all read here first.
func readShort(name string, args []string, flags ...string) (s short, err error) {
	s.given = map[string]string{}
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	// Each value is read, also of a flag given twice.
	for _, f := range flags {
		if f == "stop" || f == "all" {
			set.BoolFunc(f, "", func(value string) error {
				on, err := strconv.ParseBool(value)
				delete(s.given, f)
				if on {
					s.given[f] = "true"
				}
				return err
			})
			continue
		}
		set.Func(f, "", func(value string) (err error) {
			s.given[f] = value
			switch {
			case value == "" || strings.HasPrefix(value, "-"):
				err = errors.New("it needs a value")
			case f == "max-cost":
				if s.cost, err = usd(value, math.MaxFloat64); err != nil {
					err = fmt.Errorf("it takes US dollars, at least %.2f", leastUSD)
				}
			}
			return err
		})
	}
	// Flags may follow a word.
	for err = set.Parse(args); err == nil && set.NArg() > 0; err = set.Parse(set.Args()[1:]) {
		s.words = append(s.words, set.Arg(0))
	}
	if errors.Is(err, flag.ErrHelp) {
		s.help = true
		return s, nil
	} else if err != nil {
		return s, refused(name, "%v", err)
	}
	return s, nil
}

func (s short) has(name string) bool {
	_, ok := s.given[name]
	return ok
}

// forLinks refuses what would do nothing where it is given, or what forma
// would refuse after the old work was carried on.
func (s short) forLinks(name string) error {
	project := s.has("project") || len(s.words) > 0
	switch {
	case len(s.words) > 1 || s.has("project") && len(s.words) > 0:
		return refused(name, "give one project")
	case len(s.words) == 1 && (s.words[0] == "" || strings.HasPrefix(s.words[0], "-")):
		return refused(name, "%s names no project", tool.Quoted(s.words[0]))
	case s.has("all") && project:
		return refused(name, "give a project or --all, not both")
	case s.has("run") && (project || s.has("all") || s.has("stop") || s.has("max-cost")):
		return refused(name, "--run shows that run: give nothing else with it")
	case s.has("stop") && s.has("max-cost"):
		return refused(name, "--max-cost does nothing with --stop")
	}
	return nil
}

func (s short) forOnboard() error {
	switch {
	case len(s.words) > 1:
		return refused(".", "give one folder")
	case len(s.words) == 1 && s.words[0] == "":
		return refused(".", "an empty word names no folder")
	case s.has("run") && (len(s.words) > 0 || s.has("stop") || s.has("max-cost")):
		return refused(".", "--run shows that run: give nothing else with it")
	case s.has("stop") && s.has("max-cost"):
		return refused(".", "--max-cost does nothing with --stop")
	}
	return nil
}

// isShort says whether name is a short name of a command of forma.
func isShort(name string) bool {
	switch name {
	case "repair", "catch-up", ".", "here", "new":
		return true
	}
	return false
}

// short runs a short name, and returns only when forma was not run.
func (a *app) short(ctx context.Context, name string, args []string) int {
	var err error
	switch name {
	case "repair":
		err = a.links(ctx, "repair", repairWork, args, "project", "run", "max-cost", "stop", "all")
	case "catch-up":
		err = a.links(ctx, "catch-up", catchUpWork, args, "project", "run", "max-cost", "stop")
	case "new":
		err = a.newProject(ctx, args)
	default:
		err = a.here(ctx, args)
	}
	return a.ended(err, a.stderr)
}

// links runs `forma repair` or `forma catch-up`. The project is a word here and
// a flag there.
func (a *app) links(ctx context.Context, name, work string, args []string, flags ...string) error {
	s, err := readShort(name, args, flags...)
	if err != nil {
		return err
	}
	argv := append([]string{name}, args...)
	if s.help {
		return a.forma(ctx, nil, argv)
	}
	if err := s.forLinks(name); err != nil {
		return err
	}
	t, err := tools()
	if err != nil {
		return err
	}
	if done, err := a.leftOnLinks(ctx, t, work, s); done || err != nil {
		return err
	}
	if len(s.words) > 0 {
		argv = []string{name, "--project=" + s.words[0]}
		for _, f := range flags {
			if value, ok := s.given[f]; ok {
				argv = append(argv, "--"+f+"="+value)
			}
		}
	}
	return a.forma(ctx, []string{name}, argv)
}

// here runs `lgs .`: `forma .` in a repository, and `forma project onboard`
// elsewhere.
func (a *app) here(ctx context.Context, args []string) error {
	command := []string{"project", "onboard"}
	s, err := readShort(".", args, "run", "max-cost", "stop")
	if err != nil {
		return err
	}
	if s.help {
		return a.forma(ctx, nil, append(command, args...))
	}
	if err := s.forOnboard(); err != nil {
		return err
	}
	folder, err := os.Getwd()
	if err == nil {
		folder, err = filepath.EvalSymlinks(folder)
	}
	if err != nil {
		return fmt.Errorf("find the current folder: %w", err)
	}
	if len(s.words) == 0 && !s.has("run") && !s.has("stop") {
		if _, err := tool.GitRead(ctx, folder, nil, "rev-parse", "--git-dir"); err == nil {
			if s.has("max-cost") {
				return refused(".", "--max-cost does nothing in a repository: no model is called there")
			}
			return a.forma(ctx, nil, []string{"."})
		}
	}
	if len(s.words) == 1 {
		// The folder named, as it was recorded. forma says what is wrong with
		// one that is not there.
		folder, err = filepath.Abs(s.words[0])
		if err == nil {
			folder, err = filepath.EvalSymlinks(folder)
		}
		if err != nil {
			folder = ""
		}
	}
	if folder != "" && !s.has("run") {
		if done, err := a.leftOnFolder(ctx, folder, s); done || err != nil {
			return err
		}
	}
	argv := append(command, args...)
	if !s.has("max-cost") && !s.has("run") && !s.has("stop") {
		limit, err := configured(config.HereMaxCost, 0)
		if err != nil {
			return err
		}
		if limit > 0 {
			argv = append(argv, "--max-cost", strconv.FormatFloat(limit, 'f', -1, 64))
		}
	}
	return a.forma(ctx, command, argv)
}

// newProject runs `forma project start`, which reads its own arguments and
// refuses what it does not take before anything is made.
func (a *app) newProject(ctx context.Context, args []string) error {
	// But an empty --file it takes as none given, and goes on with the words.
	for i, x := range args {
		if x == "--file=" || x == "-file=" || x == "" && i > 0 && (args[i-1] == "--file" || args[i-1] == "-file") {
			return refused("new", "--file needs a value")
		}
	}
	command := []string{"project", "start"}
	argv := append(slices.Clone(command), args...)
	if helps(args) {
		return a.forma(ctx, command, argv)
	}
	forma, err := readyForma(ctx, command)
	if err != nil {
		return err
	}
	folder, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("find the current folder: %w", err)
	}
	// Only a repository that this run makes is committed in.
	_, none := tool.GitRead(ctx, folder, nil, "rev-parse", "--git-dir")
	return a.formaThen(ctx, forma, argv, "", func() {
		if none != nil {
			a.firstCommit(ctx, folder)
		}
	})
}

// forma replaces lgs with forma and argv. When command is given, a forma that
// does not have it is refused first.
func (a *app) forma(ctx context.Context, command, argv []string) error {
	forma, err := readyForma(ctx, command)
	if err != nil {
		return err
	}
	return route.Exec(forma, "forma", argv)
}

// readyForma is the forma of lgs, told of its planar, and refused when it has
// no such command. With no command it is only found.
func readyForma(ctx context.Context, command []string) (string, error) {
	self, dir, err := locate()
	if err != nil {
		return "", err
	}
	forma, err := route.Find(dir, self, "forma")
	if errors.Is(err, route.ErrNotFound) {
		return "", &run.Error{Code: run.ExitNoTool, Message: err.Error()}
	} else if err != nil {
		return "", err
	}
	if command == nil {
		return forma, nil
	}
	if err := hasCommand(ctx, forma, command); err != nil {
		return "", err
	}
	t, err := tools()
	if err != nil {
		return "", err
	}
	return forma, usePlanar(ctx, forma, t.Planar)
}

// hasCommand refuses a forma that has no such command: it then prints no usage
// of it.
func hasCommand(ctx context.Context, forma string, command []string) error {
	ctx, cancel := context.WithTimeout(ctx, tool.CommandWait)
	defer cancel()
	name := "forma " + strings.Join(command, " ")
	out, err := exec.CommandContext(ctx, forma, append(slices.Clone(command), "-h")...).CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil && strings.Contains(string(out), "Usage: "+name):
		return nil
	// forma exits 2 for a command it does not know.
	case err == nil, errors.As(err, &exit) && exit.ExitCode() == ExitUsage:
		return &run.Error{Code: run.ExitOld, Message: fmt.Sprintf("forma is too old for this: it has no '%s'; run 'lgs update'", name)}
	}
	return fmt.Errorf("'%s -h' failed: %w: %s", name, err, tool.Line(string(out), 500))
}

// usePlanar has forma, and the runs it starts, use the planar of lgs where
// neither the person nor forma's settings say which: a run may not find planar
// on its PATH.
func usePlanar(ctx context.Context, forma, planar string) error {
	if _, set := os.LookupEnv("FORMA_PLANAR"); set || planar == "" || saysPlanar(ctx, forma) {
		return nil
	}
	return os.Setenv("FORMA_PLANAR", planar)
}

// saysPlanar reports whether forma's settings file says which planar it uses,
// or none: the variable would override it. A forma without config has no such
// setting. A forma that cannot read its file uses no planar, and is left to it.
func saysPlanar(ctx context.Context, forma string) bool {
	var listing config.Listing
	if err := ask(ctx, forma, "list", &listing); err != nil {
		return !errors.Is(err, errNoConfig)
	}
	return slices.ContainsFunc(listing.Settings, func(e config.Entry) bool { return e.Name == "planar" && e.Source == "file" })
}
