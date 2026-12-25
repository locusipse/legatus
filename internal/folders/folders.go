// Package folders keeps the tables of Centurion's config.toml that list the
// workflow folders of an lgts install.
//
// Each table is headed [workflow_folder."lgts-<tool>"]. Only those tables are
// written or removed; every other byte of the file stays.
package folders

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Tools are the tools whose releases may hold a folder of workflows.
var Tools = []string{"forma", "planar", "legatus"}

// File names the folder's declaration, which every workflow folder holds.
const File = "workflows.json"

// Label is the name of the table for tool.
func Label(tool string) string { return "lgts-" + tool }

// Share is the folder of tool's workflows, relative to the share/ of a
// release or of the Legatus home.
func Share(tool string) string { return filepath.Join(tool, "workflows") }

// Path is the folder of tool's workflows in the Legatus home. It stays the
// same when the release changes.
func Path(home, tool string) string { return filepath.Join(home, "share", Share(tool)) }

// ErrWritten means workflow_folder is written in a way no table can be added
// to.
var ErrWritten = errors.New(`workflow_folder is not written as tables [workflow_folder."<name>"]`)

var (
	inline = regexp.MustCompile(`(?m)^[ \t]*(workflow_folder[ \t]*[=.]|\[[ \t]*workflow_folder[ \t]*\])`)
	// pathLine splits a path line into what precedes the value, the value and
	// what follows it.
	pathLine = regexp.MustCompile(`^([ \t]*path[ \t]*=[ \t]*)("(?:[^"\\]|\\.)*"|'[^']*')([ \t]*(?:#.*)?)$`)
)

func header(label string) *regexp.Regexp {
	q := regexp.QuoteMeta(label)
	return regexp.MustCompile(`^[ \t]*\[[ \t]*workflow_folder[ \t]*\.[ \t]*(?:"` + q + `"|'` + q + `'|` + q + `)[ \t]*\][ \t]*(?:#.*)?$`)
}

func marker(label string) string {
	return "# Written by lgts: the workflows of " + strings.TrimPrefix(label, "lgts-") + ". lgts keeps this table."
}

// lines splits text after each newline, so that joining gives text again.
func lines(text string) []string {
	l := strings.SplitAfter(text, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

func bare(line string) string { return strings.TrimRight(line, "\r\n") }

// table finds the label's table: its header line, its path line or -1, and
// whether it holds any other key.
func table(l []string, label string) (head, path int, other bool) {
	re := header(label)
	head, path = -1, -1
	for i, line := range l {
		s := strings.TrimSpace(line)
		switch {
		case head < 0:
			if re.MatchString(bare(line)) {
				head = i
			}
		case strings.HasPrefix(s, "["):
			return head, path, other
		case s == "" || strings.HasPrefix(s, "#"):
		case path < 0 && pathLine.MatchString(bare(line)):
			path = i
		default:
			other = true
		}
	}
	return head, path, other
}

func quote(s string) (string, error) {
	if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '"' || r == '\\' }) {
		return "", fmt.Errorf("cannot write the path %q into config.toml", s)
	}
	return `"` + s + `"`, nil
}

// Get returns the path the label's table holds; ok is false when there is no
// such table.
func Get(text, label string) (path string, ok bool) {
	l := lines(text)
	head, at, _ := table(l, label)
	if head < 0 {
		return "", false
	}
	if at < 0 {
		return "", true
	}
	v := pathLine.FindStringSubmatch(bare(l[at]))[2]
	return v[1 : len(v)-1], true
}

// Set returns text with the label's table naming path. It changes nothing
// when the table already does.
func Set(text, label, path string) (string, error) {
	value, err := quote(path)
	if err != nil {
		return text, err
	}
	if now, ok := Get(text, label); ok && now == path {
		return text, nil
	}
	l := lines(text)
	head, at, other := table(l, label)
	switch {
	case head >= 0 && at >= 0:
		m := pathLine.FindStringSubmatch(bare(l[at]))
		l[at] = m[1] + value + m[3] + l[at][len(bare(l[at])):]
		return strings.Join(l, ""), nil
	case head >= 0 && !other:
		if !strings.HasSuffix(l[head], "\n") {
			l[head] += "\n"
		}
		return strings.Join(slices.Insert(l, head+1, "path = "+value+"\n"), ""), nil
	case head >= 0:
		return text, fmt.Errorf("the table of %s holds keys lgts did not write and no path", label)
	case inline.MatchString(text):
		return text, ErrWritten
	}
	block := marker(label) + "\n[workflow_folder.\"" + label + "\"]\npath = " + value
	switch {
	case text == "":
		return block + "\n", nil
	case strings.HasSuffix(text, "\n"):
		return text + "\n" + block + "\n", nil
	}
	// No newline at the end: the block ends without one too, so that Remove
	// gives back the same bytes.
	return text + "\n\n" + block, nil
}

// Remove returns text without the label's table: the header, the path and the
// comment lgts put above them. A table that holds other keys is left, and
// reported.
func Remove(text, label string) (string, error) {
	l := lines(text)
	head, at, other := table(l, label)
	switch {
	case head < 0:
		return text, nil
	case other:
		return text, fmt.Errorf("the table of %s holds keys lgts did not write", label)
	}
	end := head
	if at >= 0 {
		end = at
	}
	// Comments between the header and the path are the person's.
	var kept []string
	for i := head + 1; i < end; i++ {
		kept = append(kept, l[i])
	}
	start, ours := head, false
	if start > 0 && bare(l[start-1]) == marker(label) {
		start, ours = start-1, true
	}
	open := !strings.HasSuffix(l[end], "\n")
	before := l[:start]
	if ours && len(before) > 0 && bare(before[len(before)-1]) == "" {
		before = before[:len(before)-1]
	}
	out := strings.Join(before, "") + strings.Join(kept, "") + strings.Join(l[end+1:], "")
	if ours && open && len(kept) == 0 {
		out = strings.TrimSuffix(out, "\n")
	}
	return out, nil
}
