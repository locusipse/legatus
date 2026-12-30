package folders

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A Grant is a table of lgs that lets one workflow use a folder or a program:
// the workflow in exactly the form its digests name. One of an earlier lgs
// holds a path alone.
type Grant struct {
	Kind, Label, Path string
	Workflow          string // name@version
	Digest            string // of its manifest and own files
	Children          string // of the workflows it starts, or ""
}

// ours is what starts the label of every table of lgs.
const ours = "lgs-"

// grantHead is the header of a table of a grant of lgs, as lgs writes it: the
// labels of earlier lgs, or "lgs-<release> <workflow> <folder|program>". Every
// other label is a person's.
var grantHead = regexp.MustCompile(`^[ \t]*\[[ \t]*(` + GrantFolder + `|` + GrantProgram + `)[ \t]*\.[ \t]*"?(` + ours + `(?:work|program|[^ "/]+ [^ "]+ (?:folder|program)))"?[ \t]*\][ \t]*(?:#.*)?$`)

var keyLine = regexp.MustCompile(`^[ \t]*([A-Za-z0-9_-]+)[ \t]*=[ \t]*("(?:[^"\\]|\\.)*"|'[^']*')[ \t]*(?:#.*)?$`)

// grantAt reads the table whose header is l[head]: the grant, the last line
// that holds a key of it, and whether it holds anything lgs does not write.
func grantAt(l []string, head int) (g Grant, end int, other bool) {
	m := grantHead.FindStringSubmatch(bare(l[head]))
	g.Kind, g.Label, end = m[1], m[2], head
	for i := head + 1; i < len(l); i++ {
		s := strings.TrimSpace(l[i])
		switch {
		case strings.HasPrefix(s, "["):
			return g, end, other
		case s == "" || strings.HasPrefix(s, "#"):
			continue
		}
		kv := keyLine.FindStringSubmatch(bare(l[i]))
		if kv == nil {
			other, end = true, i
			continue
		}
		into := map[string]*string{"path": &g.Path, "workflow": &g.Workflow, "digest": &g.Digest, "children": &g.Children}[kv[1]]
		if into == nil || *into != "" {
			other = true
		} else {
			*into = kv[2][1 : len(kv[2])-1]
		}
		end = i
	}
	return g, end, other
}

// find is the line of the header of the grant's table, or -1.
func find(l []string, kind, label string) int {
	re := header(kind, label)
	return slices.IndexFunc(l, func(line string) bool { return re.MatchString(bare(line)) })
}

// Grants are the tables of grants of lgs in text, in their order.
func Grants(text string) []Grant {
	l := lines(text)
	var out []Grant
	for i, line := range l {
		if grantHead.MatchString(bare(line)) {
			g, _, _ := grantAt(l, i)
			out = append(out, g)
		}
	}
	return out
}

var errTheirs = errors.New("holds keys lgs did not write")

// SetGrant returns text with g's table. It changes nothing when the table is
// there as it is, and refuses one that holds what lgs did not write.
func SetGrant(text string, g Grant) (string, error) {
	l := lines(text)
	if head := find(l, g.Kind, g.Label); head >= 0 {
		now, _, other := grantAt(l, head)
		if other {
			return text, fmt.Errorf("the table of %s %w", g.Label, errTheirs)
		}
		if now == g {
			return text, nil
		}
		var err error
		if text, err = RemoveGrant(text, g.Kind, g.Label); err != nil {
			return text, err
		}
	} else if inline(g.Kind).MatchString(text) {
		return text, ErrWritten
	}
	block := marker(g.Kind, g.Label) + "\n[" + g.Kind + ".\"" + g.Label + "\"]"
	if strings.ContainsAny(g.Label, "\"\\]\n") {
		return text, fmt.Errorf("cannot write the label %q into config.toml", g.Label)
	}
	for _, kv := range [][2]string{{"path", g.Path}, {"workflow", g.Workflow}, {"digest", g.Digest}, {"children", g.Children}} {
		if kv[1] == "" {
			continue
		}
		value, err := quote(kv[1])
		if err != nil {
			return text, err
		}
		block += "\n" + kv[0] + " = " + value
	}
	switch {
	case text == "":
		return block + "\n", nil
	case strings.HasSuffix(text, "\n"):
		return text + "\n" + block + "\n", nil
	}
	return text + "\n\n" + block, nil
}

// RemoveGrant returns text without the grant's table: the header, its keys and
// the comment lgs put above them. A table that holds other keys is left, and
// reported.
func RemoveGrant(text, kind, label string) (string, error) {
	l := lines(text)
	head := find(l, kind, label)
	if head < 0 {
		return text, nil
	}
	_, end, other := grantAt(l, head)
	if other {
		return text, fmt.Errorf("the table of %s %w", label, errTheirs)
	}
	// Comments between the keys are the person's.
	var kept []string
	for i := head + 1; i < end; i++ {
		if !keyLine.MatchString(bare(l[i])) {
			kept = append(kept, l[i])
		}
	}
	start, marked := head, false
	if start > 0 && bare(l[start-1]) == marker(kind, label) {
		start, marked = start-1, true
	}
	open := !strings.HasSuffix(l[end], "\n")
	before := l[:start]
	if marked && len(before) > 0 && bare(before[len(before)-1]) == "" {
		before = before[:len(before)-1]
	}
	out := strings.Join(before, "") + strings.Join(kept, "") + strings.Join(l[end+1:], "")
	if marked && open && len(kept) == 0 {
		out = strings.TrimSuffix(out, "\n")
	}
	return out, nil
}

// A Digest is what `centurion workflow digest --json` says of one workflow:
// the digest of its own files, the one over the workflows it starts, "" for one
// that starts none or misses one, and those it starts that are not there.
type Digest struct {
	Name     string
	Version  uint64
	Digest   string
	Children string
	Missing  []string
}

// At is the workflow as an entry names it.
func (d Digest) At() string { return d.Name + "@" + strconv.FormatUint(d.Version, 10) }

// Digests reads the answer of `centurion workflow digest --json`, by name. An
// answer that does not give every digest is read as none: an entry written from
// it would hold for nothing.
func Digests(answer []byte) (map[string]Digest, error) {
	var a struct {
		Format    string `json:"format"`
		Workflows []struct {
			Name     string   `json:"name"`
			Version  uint64   `json:"version"`
			Content  string   `json:"content_sha256"`
			Children *string  `json:"children_sha256"`
			Missing  []string `json:"missing"`
		} `json:"workflows"`
	}
	if json.Unmarshal(answer, &a) != nil || a.Format != "centurion.workflow-digests.v1" {
		return nil, errors.New("unrecognized answer")
	}
	out := map[string]Digest{}
	for _, w := range a.Workflows {
		if w.Name == "" || !isDigest(w.Content) || w.Missing == nil || w.Children == nil || *w.Children != "" && !isDigest(*w.Children) {
			return nil, fmt.Errorf("unrecognized answer: it does not give the digests of %q", w.Name)
		}
		out[w.Name] = Digest{w.Name, w.Version, w.Content, *w.Children, w.Missing}
	}
	return out, nil
}

// isDigest says whether s is 64 hexadecimal digits, as Centurion writes them.
func isDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}

// Allow is the two tables that let the workflow d use folder and program,
// labelled with what they are of.
func Allow(of string, d Digest, folder, program string) []Grant {
	g := func(kind, what, path string) Grant {
		return Grant{Kind: kind, Label: ours + of + " " + d.Name + " " + what, Path: path, Workflow: d.At(), Digest: d.Digest, Children: d.Children}
	}
	return []Grant{g(GrantFolder, "folder", folder), g(GrantProgram, "program", program)}
}
