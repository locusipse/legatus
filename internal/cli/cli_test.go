package cli

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	etcli "github.com/locusipse/etcli-go"
)

func TestTree(t *testing.T) {
	if err := etcli.Check((&app{}).tree()); err != nil {
		t.Fatal(err)
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LEGATUS_HOME", "")
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name, args string
		code       int
		out        string // on stdout
		err        string // on stderr
	}{
		{"no arguments print help", "", ExitOK, "uninstall", ""},
		{"help", "--help", ExitOK, "centurion", ""},
		{"version", "--version", ExitOK, "lgts test", ""},
		{"unknown command", "frobnicate", ExitUsage, "", "unknown subcommand"},
		{"repair without forma", "repair", ExitNoTool, "", "run 'lgts install'"},
		{"catch-up with a bad limit", "catch-up --max-cost none", ExitUsage, "", "--max-cost takes US dollars"},
		{"a project and all", "repair app --all", ExitUsage, "", "not both"},
		{"a step without forma", "step repair-read", ExitFailed, "", "run 'lgts install'"},
		{"unknown flag", "install --home /x", ExitUsage, "", "unknown flag"},
		{"extra argument", "uninstall now", ExitUsage, "", "error"},
		{"empty release", "install --release= --from-dir .", ExitUsage, "", "--release needs a name"},
		{"update with nothing installed", "update", ExitFailed, "", "run 'lgts install'"},
		{"check with nothing installed", "check", ExitFailed, "nothing is installed", ""},
		{"uninstall with nothing installed", "uninstall", ExitFailed, "", "nothing is installed"},
		{"a tool that is nowhere", "forma --help", ExitNoTool, "", "run 'lgts install'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errw bytes.Buffer
			code := Run(context.Background(), strings.Fields(tc.args), &out, &errw, "test")
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s%s", code, tc.code, out.String(), errw.String())
			}
			if !strings.Contains(out.String(), tc.out) || !strings.Contains(errw.String(), tc.err) {
				t.Fatalf("stdout %q\nstderr %q", out.String(), errw.String())
			}
		})
	}
}

func TestRelativeHomeIsRefused(t *testing.T) {
	t.Setenv("LEGATUS_HOME", "relative")
	var out, errw bytes.Buffer
	if code := Run(context.Background(), []string{"check"}, &out, &errw, "test"); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat("relative"); err == nil {
		t.Fatal("created a folder")
	}
}
