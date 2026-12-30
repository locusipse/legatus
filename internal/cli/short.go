package cli

// repair, catch-up, `lgs .` and new are short names of Forma's commands: lgs
// replaces itself with forma, so what is written and the exit status are
// forma's.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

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

// A flagKind is what a flag takes.
type flagKind int

const (
	isSet  flagKind = iota // nothing
	isName                 // a project or the ID of a run
	isCost                 // US dollars
)

var (
	repairFlags  = map[string]flagKind{"project": isName, "run": isName, "max-cost": isCost, "stop": isSet, "all": isSet}
	catchUpFlags = map[string]flagKind{"project": isName, "run": isName, "max-cost": isCost, "stop": isSet}
	onboardFlags = map[string]flagKind{"run": isName, "max-cost": isCost, "stop": isSet}
)

// refused is an argument that lgs does not take, said before anything starts.
func refused(name, format string, a ...any) error {
	return fmt.Errorf("%w: lgs %s: "+format, append([]any{errUsage, name}, a...)...)
}

// readShort reads the arguments of the short name as forma reads its flags.
// What the old work left is carried on before forma sees them, so they are all
// read here first.
func readShort(name string, args []string, kinds map[string]flagKind) (short, error) {
	s := short{given: map[string]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			s.words = append(s.words, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			s.words = append(s.words, a)
			continue
		}
		flag, value, joined := strings.Cut(strings.TrimPrefix(a[1:], "-"), "=")
		if flag == "h" || flag == "help" {
			s.help = true
			return s, nil
		}
		kind, ok := kinds[flag]
		switch {
		case !ok:
			return s, refused(name, "it has no flag %s", tool.Quoted(a))
		case kind == isSet:
			on := true
			if joined {
				var err error
				if on, err = strconv.ParseBool(value); err != nil {
					return s, refused(name, "%s is true or false", tool.Quoted(a))
				}
			}
			delete(s.given, flag)
			if on {
				s.given[flag] = ""
			}
			continue
		case !joined && i+1 == len(args):
			return s, refused(name, "%s needs a value", a)
		case !joined:
			i++
			value = args[i]
		}
		switch kind {
		case isName:
			if value == "" || strings.HasPrefix(value, "-") {
				return s, refused(name, "--%s needs a value, not %s", flag, tool.Quoted(value))
			}
		case isCost:
			cost, err := usd(value, math.MaxFloat64)
			if err != nil {
				return s, err
			}
			s.cost = cost
		}
		s.given[flag] = value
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
		err = a.links(ctx, "repair", repairWork, repairFlags, args)
	case "catch-up":
		err = a.links(ctx, "catch-up", catchUpWork, catchUpFlags, args)
	case "new":
		err = a.newProject(ctx, args)
	default:
		err = a.here(ctx, args)
	}
	return a.ended(err, a.stderr)
}

// links runs `forma repair` or `forma catch-up`. The project is a word here and
// a flag there.
func (a *app) links(ctx context.Context, name, work string, kinds map[string]flagKind, args []string) error {
	s, err := readShort(name, args, kinds)
	if err != nil {
		return err
	}
	argv := append([]string{name}, args...)
	if !s.has("project") && len(s.words) > 0 {
		argv = append([]string{name}, translated(args, s.words[0])...)
	}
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
	return a.forma(ctx, []string{name}, argv)
}

// translated is args with the word, where it first stands alone, as --project.
func translated(args []string, word string) []string {
	var out []string
	done, value := false, false
	for _, a := range args {
		switch {
		case value:
			value = false
		case a == "--" && !done:
			continue
		case len(a) > 1 && a[0] == '-':
			name := strings.TrimPrefix(a[1:], "-")
			value = name == "run" || name == "max-cost" || name == "project"
		case a == word && !done:
			out, done = append(out, "--project"), true
		}
		out = append(out, a)
	}
	return out
}

// here runs `lgs .`: `forma .` in a repository, and `forma project onboard`
// elsewhere.
func (a *app) here(ctx context.Context, args []string) error {
	command := []string{"project", "onboard"}
	s, err := readShort(".", args, onboardFlags)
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

// newProject runs `forma project start`. The words of a prompt are given in a
// file that forma opens: one that starts with a dash is no flag there, and
// standard input stays the terminal that the questions are asked on.
func (a *app) newProject(ctx context.Context, args []string) error {
	command := []string{"project", "start"}
	var flags, words []string
	file, dash := false, false
	for i := 0; i < len(args); i++ {
		x := args[i]
		if x == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if x == "-" {
			dash = true
		}
		if len(x) < 2 || x[0] != '-' {
			words = append(words, x)
			continue
		}
		name, value, joined := strings.Cut(strings.TrimPrefix(x[1:], "-"), "=")
		switch name {
		case "h", "help":
			return a.forma(ctx, nil, append(command, "-h"))
		case "name", "max-cost", "file":
		default:
			return fmt.Errorf("%w: %s is read as a flag, and lgs new has none of that name; put -- before the words of a prompt that start with a dash",
				errUsage, tool.Quoted(x))
		}
		file = file || name == "file"
		flags = append(flags, x)
		if !joined {
			if i+1 == len(args) {
				return fmt.Errorf("%w: %s needs a value", errUsage, x)
			}
			i++
			value = args[i]
			flags = append(flags, value)
		}
		if value == "" {
			return fmt.Errorf("%w: --%s needs a value", errUsage, name)
		}
		if name == "max-cost" {
			// forma intake takes no more.
			if cost, err := usd(value, math.MaxFloat64); err != nil || cost > mostIntakeUSD {
				return refused("new", "--max-cost takes US dollars, from %.2f to %.0f", leastUSD, mostIntakeUSD)
			}
		}
	}
	switch {
	case file && len(words) > 0:
		return fmt.Errorf("%w: give one prompt: words, --file or standard input, not two", errUsage)
	case dash && len(words) > 1:
		return fmt.Errorf("%w: give one prompt: a word - alone means standard input; quote the whole prompt to keep the - in it", errUsage)
	}
	argv := append(command, flags...)
	switch {
	case dash:
		argv = append(argv, "-")
	case len(words) > 0:
		path, err := given(strings.Join(words, " "))
		if err != nil {
			return fmt.Errorf("hand forma the prompt: %w; nothing was made", err)
		}
		argv = append(argv, "--file", path)
	}
	return a.forma(ctx, command, argv)
}

// given is a path at which the program that replaces this one reads text: an
// open file that has no name, so nothing is left behind.
func given(text string) (string, error) {
	f, err := os.CreateTemp("", "lgs-prompt-*")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := os.Remove(f.Name()); err != nil {
		return "", err
	}
	if _, err := f.WriteString(text); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	// The copy stays open in the program that replaces this one.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return "", err
	}
	return "/dev/fd/" + strconv.Itoa(fd), nil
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
