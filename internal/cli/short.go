package cli

// repair, catch-up, `lgs .` and new are short names of Forma's commands: lgs
// replaces itself with forma, so what is written and the exit status are
// forma's.

import (
	"context"
	"errors"
	"fmt"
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

// A short is a command of forma and the arguments typed for it: its flags, the
// value of each with the flag, and the words that are no flag.
type short struct {
	command []string
	flags   []string
	words   []string
	given   map[string]string // the flags by name, without their dashes
}

// parseShort reads args. values are the flags that take one.
func parseShort(command []string, args []string, values ...string) short {
	s := short{command: command, given: map[string]string{}}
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
		name, value, joined := strings.Cut(strings.TrimPrefix(a[1:], "-"), "=")
		s.flags = append(s.flags, a)
		if !joined && slices.Contains(values, name) && i+1 < len(args) {
			i++
			value = args[i]
			s.flags = append(s.flags, value)
		}
		s.given[name] = value
	}
	return s
}

func (s short) has(name string) bool {
	_, ok := s.given[name]
	return ok
}

func (s short) help() bool { return s.has("h") || s.has("help") }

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
		err = a.links(ctx, "repair", repairWork, args)
	case "catch-up":
		err = a.links(ctx, "catch-up", catchUpWork, args)
	case "new":
		err = a.newProject(ctx, args)
	default:
		err = a.here(ctx, args)
	}
	return a.ended(err, a.stderr)
}

// links runs `forma repair` or `forma catch-up`. The project is a word here and
// a flag there.
func (a *app) links(ctx context.Context, name, work string, args []string) error {
	s := parseShort([]string{name}, args, "project", "run", "max-cost")
	argv := append([]string{name}, args...)
	if !s.has("project") && len(s.words) > 0 {
		argv = append([]string{name}, translated(args, s.words[0])...)
	}
	if s.help() {
		return a.forma(ctx, nil, argv)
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
	s := parseShort(command, args, "run", "max-cost")
	if s.help() {
		return a.forma(ctx, nil, append(command, args...))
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
			// There is nothing to spend there.
			argv := []string{"."}
			for name := range s.given {
				if name != "max-cost" {
					argv = append(argv, args...)
					break
				}
			}
			return a.forma(ctx, nil, argv)
		}
	}
	if len(s.words) == 0 {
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
		name, _, joined := strings.Cut(strings.TrimPrefix(x[1:], "-"), "=")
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
			flags = append(flags, args[i])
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
	self, dir, err := locate()
	if err != nil {
		return err
	}
	forma, err := route.Find(dir, self, "forma")
	if errors.Is(err, route.ErrNotFound) {
		return &run.Error{Code: run.ExitNoTool, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if command != nil {
		if err := hasCommand(ctx, forma, command); err != nil {
			return err
		}
		t, err := tools()
		if err != nil {
			return err
		}
		if err := usePlanar(ctx, forma, t.Planar); err != nil {
			return err
		}
	}
	return route.Exec(forma, "forma", argv)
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
