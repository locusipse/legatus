package cli

// `lgs config` lists, sets, unsets and checks the settings of lgs and of every tool.
// A tool's settings are read and written by the tool's own `config` command:
// lgs never opens a tool's file.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	etcli "github.com/locusipse/etcli-go"

	"github.com/locusipse/legatus/internal/config"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	self = "lgs" // the name lgs's own settings go by
	// exitPerson is lgs's code of a change that only a person at a terminal
	// makes, and toolPerson the tools'. In lgs, 4 is a tool that is too old.
	exitPerson = 8
	toolPerson = 4
)

type configReadArgs struct {
	Tool *string
	Json bool
}

type configSetArgs struct{ Tool, Name, Value string }

type configUnsetArgs struct{ Tool, Name string }

// configTool accepts lgs or the name of a tool.
func configTool(name string) string {
	if _, ok := home.Lookup(name); ok || name == self {
		return ""
	}
	return "not one of lgs, forma, planar or centurion"
}

func (a *app) configCommand() etcli.Cmd {
	only := []etcli.Positional{{Name: "tool", Optional: true, Desc: "Only this tool's (lgs for lgs's own)", Validator: configTool}}
	asJSON := []etcli.Flag{{Long: "--json", Kind: etcli.Bool, Default: false, Desc: "Print one JSON document"}}
	return etcli.Cmd{
		Name: "config", Desc: "List, set, unset and check the settings of lgs and the tools",
		LongDesc: "List, set, unset and check the settings of lgs and of every tool, through the tool that\n" +
			"owns each. A tool that is missing, or has no config command, is named. set and unset\n" +
			"change a setting that widens what a run may do only with a person at a terminal (exit 8\n" +
			"otherwise).",
		Cmds: []etcli.Cmd{
			{Name: "list", Desc: "Every setting, its value and where that is set", Flags: asJSON, Positionals: only, Run: etcli.Handle(a.configList)},
			{
				Name: "set", Desc: "Have the owner of a setting check a value and write it",
				Positionals: []etcli.Positional{
					{Name: "tool", Desc: "lgs, forma, planar or centurion", Validator: configTool},
					{Name: "name", Desc: "The setting"},
					{Name: "value", Desc: "Its value"},
				},
				Run: etcli.Handle(a.configSet),
			},
			{
				Name: "unset", Desc: "Have the owner of a setting return it to its default",
				Positionals: []etcli.Positional{
					{Name: "tool", Desc: "lgs, forma, planar or centurion", Validator: configTool},
					{Name: "name", Desc: "The setting"},
				},
				Run: etcli.Handle(a.configUnset),
			},
			{Name: "check", Desc: "Check every value", Flags: asJSON, Positionals: only, Run: etcli.Handle(a.configCheck)},
		},
	}
}

// configured is what --max-cost stands for when it is not given: what
// config.toml of the Legatus home sets for name, else standard.
func configured(name string, standard float64) (float64, error) {
	_, dir, err := locate()
	if err != nil {
		return 0, err
	}
	v, set, err := config.USD(dir, name)
	if err != nil || !set {
		return standard, err
	}
	return v, nil
}

// A toolAnswer is one tool's part of a document: what it said, or why it said
// nothing.
type toolAnswer[T any] struct {
	Tool string `json:"tool"`
	// Unavailable says that the tool is not installed or has no config.
	Unavailable string `json:"unavailable,omitempty"`
	// Error says that it has one and failed.
	Error    string `json:"error,omitempty"`
	Document *T     `json:"config,omitempty"`
}

type configDocument[T any] struct {
	Format string          `json:"format"`
	Tools  []toolAnswer[T] `json:"tools"`
}

var errNoConfig = errors.New("has no config command")

// toolProgram is the program of a tool, as lgs passes commands to it.
func toolProgram(name string) (string, error) {
	me, dir, err := locate()
	if err != nil {
		return "", err
	}
	return route.Find(dir, me, name)
}

// centurionFile is the file a person edits while Centurion has no config
// command: in the home they set, else in the install's, else in Centurion's
// own.
func centurionFile(dir string) string {
	t, _ := home.Lookup("centurion")
	at := os.Getenv(t.Setting)
	if at == "" {
		if _, err := manifest.Read(dir); err == nil {
			at = filepath.Join(dir, t.Name)
		} else if user, err := os.UserHomeDir(); err == nil {
			at = filepath.Join(user, t.Default)
		} else {
			return "its " + config.FileName
		}
	}
	return filepath.Join(at, config.FileName)
}

// ask runs `<tool> config <verb> --json` and reads its document into into. A
// tool that does not know the command exits 2; one that answers with anything
// but the document is as old.
func ask(ctx context.Context, program, verb string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, tool.CommandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "config", verb, "--json")
	cmd.WaitDelay = time.Second
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	err := cmd.Run()
	var format struct {
		Format string `json:"format"`
	}
	if json.Unmarshal(out.Bytes(), &format) == nil && format.Format == config.Format {
		// check exits 1 with its document when it found a problem.
		return json.Unmarshal(out.Bytes(), into)
	}
	var exit *exec.ExitError
	switch {
	case err == nil, errors.As(err, &exit) && exit.ExitCode() == 2:
		return errNoConfig
	case said.Len() > 0:
		return errors.New(strings.TrimSpace(said.String()))
	}
	return err
}

// answers asks lgs itself and each tool that only names.
func answers[T any](ctx context.Context, only *string, verb string, own func(dir string) (T, error)) ([]toolAnswer[T], error) {
	names := []string{self}
	for _, t := range home.Tools {
		names = append(names, t.Name)
	}
	if only != nil {
		names = []string{*only}
	}
	_, dir, err := locate()
	if err != nil {
		return nil, err
	}
	var all []toolAnswer[T]
	for _, name := range names {
		answer := toolAnswer[T]{Tool: name}
		var document T
		if name == self {
			document, err = own(dir)
		} else {
			var program string
			if program, err = toolProgram(name); err == nil {
				err = ask(ctx, program, verb, &document)
			}
		}
		switch {
		case errors.Is(err, route.ErrNotFound):
			answer.Unavailable = "not installed; run 'lgs install'"
		case errors.Is(err, errNoConfig) && name == "centurion":
			// No version of Centurion has the command, so none is too old.
			answer.Unavailable = "this version has no settings to show here; edit " + centurionFile(dir)
		case errors.Is(err, errNoConfig):
			answer.Unavailable = "too old: it has no config command; run 'lgs update' when a release has it"
		case err != nil:
			answer.Error = tool.Line(err.Error(), 500)
		default:
			answer.Document = &document
		}
		all = append(all, answer)
	}
	return all, nil
}

func (a *app) document(document any) error {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(document)
}

// failed says how many tools did not answer though they have the command.
func failed[T any](all []toolAnswer[T]) error {
	var names []string
	for _, t := range all {
		if t.Error != "" {
			names = append(names, t.Tool)
		}
	}
	if len(names) > 0 {
		return fmt.Errorf("could not read the settings of %s", strings.Join(names, ", "))
	}
	return nil
}

func (a *app) configList(ctx context.Context, args *configReadArgs) error {
	all, err := answers(ctx, args.Tool, "list", config.List)
	if err != nil {
		return err
	}
	if args.Json {
		if err := a.document(configDocument[config.Listing]{config.Format, all}); err != nil {
			return err
		}
		return failed(all)
	}
	w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TOOL\tNAME\tVALUE\tSOURCE\tDEFAULT\tWIDENS\tALLOWED")
	var notes []string
	for _, t := range all {
		if t.Document == nil {
			notes = append(notes, t.Tool+": "+t.Unavailable+t.Error)
			continue
		}
		for _, e := range t.Document.Settings {
			widens, source := "no", e.Source
			if e.Widens {
				widens = "yes"
			}
			switch source {
			case "env":
				source += " " + e.Env
			case "installed":
				source += " " + e.InstalledEnv
			case "file":
				source += " " + t.Document.File
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.Tool, cell(e.Name), cell(e.Value), cell(source), cell(e.Default), widens, cell(allowed(e.Allowed)))
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, note := range notes {
		fmt.Fprintln(a.stdout, note)
	}
	return failed(all)
}

// cell is a tool's text in a table.
func cell(text string) string {
	if text == "" {
		return "-"
	}
	return tool.Line(text, 300)
}

func allowed(a config.Allowed) string {
	switch {
	case len(a.Choices) > 0:
		return strings.Join(a.Choices, ", ")
	case a.Max > 0:
		return fmt.Sprintf("%v to %v", a.Min, a.Max)
	}
	return a.Note
}

func (a *app) configCheck(ctx context.Context, args *configReadArgs) error {
	all, err := answers(ctx, args.Tool, "check", config.Check)
	if err != nil {
		return err
	}
	problems := 0
	for _, t := range all {
		if t.Document != nil {
			problems += len(t.Document.Problems)
		}
	}
	if args.Json {
		if err := a.document(configDocument[config.Report]{config.Format, all}); err != nil {
			return err
		}
	} else {
		for _, t := range all {
			switch {
			case t.Document == nil:
				fmt.Fprintf(a.stdout, "%s: %s\n", t.Tool, t.Unavailable+t.Error)
				continue
			case len(t.Document.Problems) == 0:
				fmt.Fprintf(a.stdout, "%s: the settings are sound\n", t.Tool)
			}
			for _, p := range t.Document.Problems {
				fmt.Fprintf(a.stdout, "%s: refused (%s): %s\n", t.Tool, cell(p.Source), cell(p.Problem))
			}
			for _, name := range t.Document.Unknown {
				fmt.Fprintf(a.stdout, "%s: not a setting, left alone: %s\n", t.Tool, cell(name))
			}
		}
	}
	if problems == 1 {
		return errors.New("1 value is refused")
	}
	if problems > 0 {
		return fmt.Errorf("%d values are refused", problems)
	}
	return failed(all)
}

// person is the refusal of a change that only a person makes.
// words are what that person types after `lgs config`.
func person(setting, why string, words ...string) error {
	for i := range words {
		words[i] = shellWord(words[i])
	}
	return &run.Error{Code: exitPerson, Message: fmt.Sprintf("%s widens what a run may do%s, so only a person at a terminal sets it; nothing was changed. "+
		"Ask the person to run, in a terminal: lgs config %s", setting, why, strings.Join(words, " "))}
}

// shellWord is a value as a person can type it.
func shellWord(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\n\"'\\$`&|;<>()*?[]{}#!~") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (a *app) configSet(ctx context.Context, args *configSetArgs) error {
	if args.Tool == self {
		return a.setOwn(args.Name, args.Value)
	}
	return a.owners(ctx, args.Tool, "set", args.Name, args.Value)
}

func (a *app) configUnset(ctx context.Context, args *configUnsetArgs) error {
	if args.Tool == self {
		return a.unsetOwn(args.Name)
	}
	return a.owners(ctx, args.Tool, "unset", args.Name)
}

// owners runs `<tool> config <verb> <words>`, the tool's own change.
func (a *app) owners(ctx context.Context, name, verb string, words ...string) error {
	// The tool would take such a word as a flag of its own, and change nothing.
	if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, "-") }) {
		return fmt.Errorf("no setting or value starts with '-'; nothing was changed")
	}
	program, err := toolProgram(name)
	if errors.Is(err, route.ErrNotFound) {
		return &run.Error{Code: ExitNoTool, Message: err.Error()}
	} else if err != nil {
		return err
	}
	var listing config.Listing
	if err := ask(ctx, program, "list", &listing); errors.Is(err, errNoConfig) && name == "centurion" {
		_, dir, err := locate()
		if err != nil {
			return err
		}
		return fmt.Errorf("this version of centurion has no settings to change here; nothing was changed; edit %s", centurionFile(dir))
	} else if errors.Is(err, errNoConfig) {
		return fmt.Errorf("this %s is too old: it has no config command; nothing was changed", name)
	} else if err != nil {
		return err
	}
	// The tool checks the value, then asks the person itself. It has the
	// terminal, and its exit code is lgs's. With nobody there, what it says
	// waits: for a change that needs a person lgs names its own command.
	var said bytes.Buffer
	nobody := terminal() == nil
	cmd := exec.CommandContext(ctx, program, append([]string{"config", verb}, words...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, a.stdout, a.stderr
	if nobody {
		cmd.Stderr = &said
	}
	err = cmd.Run()
	var exit *exec.ExitError
	code := 0
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	if code == toolPerson {
		return person(words[0], "", append([]string{verb, name}, words...)...)
	}
	if _, werr := a.stderr.Write(said.Bytes()); werr != nil {
		return werr
	}
	if code > 0 {
		return &run.Error{Code: code, Message: name + " did not " + verb + " " + words[0]}
	}
	return err
}

func (a *app) setOwn(name, value string) error {
	_, dir, err := locate()
	if err != nil {
		return err
	}
	change, err := config.Prepare(dir, name, value)
	if err != nil {
		return fmt.Errorf("%w; nothing was changed", err)
	}
	path, err := a.make(change, fmt.Sprintf("Set it to %q?", value), "set", self, name, value)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "set %s = %s in %s\n", name, value, path)
	return nil
}

func (a *app) unsetOwn(name string) error {
	_, dir, err := locate()
	if err != nil {
		return err
	}
	change, set, err := config.Unset(dir, name)
	if err != nil {
		return fmt.Errorf("%w; nothing was changed", err)
	}
	if !set {
		fmt.Fprintf(a.stdout, "%s is not set in %s; nothing was changed\n", name, filepath.Join(dir, config.FileName))
		return nil
	}
	path, err := a.make(change, fmt.Sprintf("Remove the line %q, with any comment on it?", change.Line), "unset", self, name)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "unset %s in %s\nremoved the line, with any comment on it: %s\n", name, path, cell(change.Line))
	return nil
}

// make writes a change of lgs's own, after a person has agreed to one that
// widens what a run may do.
func (a *app) make(change config.Change, question string, words ...string) (string, error) {
	if change.Widens != "" {
		in := terminal()
		if in == nil {
			return "", person(change.Name, " ("+change.Widens+")", words...)
		}
		fmt.Fprintf(a.stderr, "%s widens what a run may do: %s.\n%s Type yes: ", change.Name, change.Widens, question)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(answer) != "yes" {
			return "", errors.New("not agreed; nothing was changed")
		}
	}
	return change.Write()
}
