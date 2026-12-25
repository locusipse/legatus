package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A blank line ends a Markdown table: a row after it has no header and renders
// as text.
func TestMarkdownTableRowsBelongToATable(t *testing.T) {
	separator := regexp.MustCompile(`^\|( *:?-+:? *\|)+$`)
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "vendor" || d.Name() == "dist" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(text), "\n")
		fenced, table := false, false
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				fenced = !fenced
			}
			row := !fenced && strings.HasPrefix(line, "|")
			if row && !table && (i+1 >= len(lines) || !separator.MatchString(lines[i+1])) {
				t.Errorf("%s:%d: a table row with no header above it", path, i+1)
			}
			table = row
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
