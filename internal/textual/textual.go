// Package textual words what a project or a repository gave, and names values
// by their content. It reads and writes nothing.
package textual

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxName is how many bytes of a name are shown.
const MaxName = 200

// Quoted is a name in quotes on one line.
func Quoted(name string) string { return strconv.Quote(Line(name, MaxName)) }

// Line makes text one line of at most max bytes, so that it cannot pose as
// other lines of what a person is shown.
func Line(text string, max int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(text) <= max {
		return text
	}
	for max > 0 && !utf8.RuneStart(text[max]) {
		max--
	}
	return text[:max] + " [cut]"
}

// Digest names a value by its content.
func Digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain values are given
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Plain reports whether text is one line as it is.
func Plain(text string) bool { return Line(text, len(text)) == text }

// ShellWord is a value as a person can type it in a shell.
func ShellWord(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\n\"'\\$`&|;<>()*?[]{}#!~") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
