package folders

import (
	"errors"
	"strings"
	"testing"
)

const person = `# my settings
[daemon]
idle_exit = "9m" # mine

[workflow_folder."acme"]
path = '/opt/acme'
`

func TestSetAndRemoveKeepTheRest(t *testing.T) {
	for name, text := range map[string]string{
		"empty": "", "a table of the person's": person, "no newline at the end": "[a]\nb = 1",
		"blank lines at the end": "[a]\n\n\n", "CRLF": "[a]\r\nb = 1\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			out := text
			for _, tool := range Tools {
				var err error
				if out, err = Set(out, WorkflowFolder, Label(tool), Path("/h", tool)); err != nil {
					t.Fatal(err)
				}
			}
			if !strings.HasPrefix(out, text) {
				t.Fatalf("the text changed:\n%q", out)
			}
			for _, tool := range Tools {
				if got, ok := Get(out, WorkflowFolder, Label(tool)); !ok || got != "/h/share/"+tool+"/workflows" {
					t.Fatalf("%s: %q %v", tool, got, ok)
				}
				again, err := Set(out, WorkflowFolder, Label(tool), Path("/h", tool))
				if err != nil || again != out {
					t.Fatalf("not idempotent: %v\n%q", err, again)
				}
			}
			for _, order := range [][]string{{"forma", "planar", "legatus"}, {"legatus", "planar", "forma"}, {"planar", "forma", "legatus"}} {
				back := out
				for _, tool := range order {
					var err error
					if back, err = Remove(back, WorkflowFolder, Label(tool)); err != nil {
						t.Fatal(err)
					}
				}
				if back != text {
					t.Fatalf("removed in order %v:\n%q\nwas\n%q", order, back, text)
				}
			}
		})
	}
}

func TestSetMovesOnlyTheValue(t *testing.T) {
	text := "[workflow_folder.lgs-forma] # here\npath = '/old' # why\n[x]\n"
	out, err := Set(text, WorkflowFolder, "lgs-forma", "/new")
	if want := "[workflow_folder.lgs-forma] # here\npath = \"/new\" # why\n[x]\n"; err != nil || out != want {
		t.Fatalf("%q %v", out, err)
	}
}

func TestWhatIsNotOursIsLeft(t *testing.T) {
	added := "[workflow_folder.\"lgs-forma\"]\npath = \"/h\"\nmore = 1\n"
	if out, err := Remove(added, WorkflowFolder, "lgs-forma"); err == nil || out != added {
		t.Fatalf("%q %v", out, err)
	}
	for _, text := range []string{"workflow_folder = {}\n", "[workflow_folder]\n", "workflow_folder.a.path = \"/x\"\n"} {
		if out, err := Set(text, WorkflowFolder, "lgs-forma", "/h"); !errors.Is(err, ErrWritten) || out != text {
			t.Errorf("%q: %q %v", text, out, err)
		}
	}
	if _, err := Set("", WorkflowFolder, "lgs-forma", `/a"b`); err == nil {
		t.Error("a path with a quote was written")
	}
	commented := "[workflow_folder.\"lgs-forma\"]\n# mine\npath = \"/h\"\n"
	if out, err := Remove(commented, WorkflowFolder, "lgs-forma"); err != nil || out != "# mine\n" {
		t.Fatalf("%q %v", out, err)
	}
}
