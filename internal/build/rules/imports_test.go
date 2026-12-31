package rules

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The rules decide from data alone: neither this package nor one of the
// module's that it imports, directly or through others, imports anything that
// could read git or a file, write one or start a program. fmt is allowed, so
// what is printed through it is not caught.
func TestTheRulesImportNothingThatActs(t *testing.T) {
	const module = "github.com/locusipse/legatus/"
	allowed := []string{"crypto/sha256", "encoding/hex", "encoding/json", "fmt", "maps", "path", "regexp", "slices", "strconv", "strings",
		"unicode", "unicode/utf8"}
	seen := map[string]bool{}
	todo := []string{"internal/build/rules"}
	for len(todo) > 0 {
		pkg := todo[0]
		todo = todo[1:]
		entries, err := os.ReadDir(filepath.Join("../../..", pkg))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				// Code in another language is not read here: there is none.
				if ext := filepath.Ext(name); slices.Contains([]string{".c", ".s", ".syso"}, ext) {
					t.Errorf("%s/%s", pkg, name)
				}
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../../..", pkg, name), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range f.Imports {
				path, err := strconv.Unquote(i.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch own, ok := strings.CutPrefix(path, module); {
				case ok && !seen[own]:
					seen[own] = true
					todo = append(todo, own)
				case !ok && !slices.Contains(allowed, path):
					t.Errorf("%s/%s imports %s", pkg, name, path)
				}
			}
		}
	}
	// What was looked at, so that an empty walk does not pass.
	if !seen["internal/inquiry"] || !seen["internal/textual"] {
		t.Error("not followed", seen)
	}
}
