// Package config holds what a person can set for lgs itself, in config.toml of
// the Legatus home, and the shape of the documents in which lgs and every tool
// describe their settings.
package config

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/onboard"
)

// FileName is the settings file in the Legatus home.
const FileName = "config.toml"

// Format names the shape of the documents, which is the tools' too.
const Format = "config.v1"

// Names of lgs's settings.
const (
	BuildMaxCost = "build.max_cost"
	HereMaxCost  = "here.max_cost"
	leastUSD     = 0.05
)

// Allowed says which values a setting takes.
type Allowed struct {
	Choices []string `json:"choices,omitempty"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// An Entry is one setting as it is now.
type Entry struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Default string `json:"default"`
	Value   string `json:"value"`
	Source  string `json:"source"` // default, installed, file or env
	Env     string `json:"env"`
	// InstalledEnv names the variable of a tool's installed default.
	InstalledEnv string  `json:"installed_env,omitempty"`
	Allowed      Allowed `json:"allowed"`
	Widens       bool    `json:"widens"`
}

// A Listing is what `config list --json` prints.
type Listing struct {
	Format   string  `json:"format"`
	File     string  `json:"file"`
	Settings []Entry `json:"settings"`
}

// A Problem is a value that is refused.
type Problem struct {
	Name    string `json:"name"`
	Source  string `json:"source"`
	Problem string `json:"problem"`
}

// A Report is what `config check --json` prints.
type Report struct {
	Format   string    `json:"format"`
	File     string    `json:"file"`
	Problems []Problem `json:"problems"`
	// Unknown are keys of the file that are no setting. They are kept.
	Unknown []string `json:"unknown"`
}

type setting struct {
	name, standard string
	allowed        Allowed
	widens         string
}

// all are lgs's settings. Each is money a model may spend.
var all = []setting{
	{BuildMaxCost, usd(build.DefaultUSD), Allowed{Min: leastUSD, Max: build.MostUSD},
		"it is the most lgs build may spend, in USD"},
	{HereMaxCost, usd(onboard.DefaultMaxUSD), Allowed{Min: leastUSD, Max: onboard.MostMaxUSD},
		"it is the most lgs . may spend, in USD"},
}

func usd(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func find(name string) (setting, error) {
	for _, s := range all {
		if s.name == name {
			return s, nil
		}
	}
	return setting{}, fmt.Errorf("there is no setting %q", name)
}

func (s setting) check(value string) error {
	v, err := strconv.ParseFloat(value, 64)
	if !wholeNumber.MatchString(value) || err != nil || v < s.allowed.Min || v > s.allowed.Max {
		return fmt.Errorf("%s takes %v to %v, not %q", s.name, s.allowed.Min, s.allowed.Max, value)
	}
	return nil
}

func path(home string) string { return filepath.Join(home, FileName) }

// USD is what the file of the home sets for name; set is false when it sets
// nothing.
func USD(home, name string) (value float64, set bool, err error) {
	s, err := find(name)
	if err != nil {
		return 0, false, err
	}
	f, err := load(path(home))
	if err != nil {
		return 0, false, err
	}
	e, there := f.entries[name]
	if !there {
		return 0, false, nil
	}
	if err := s.check(e.value); err != nil {
		return 0, false, fmt.Errorf("%s: %w; see lgs config check", path(home), err)
	}
	value, err = strconv.ParseFloat(e.value, 64)
	return value, true, err
}

// List gives every setting of lgs.
func List(home string) (Listing, error) {
	listing := Listing{Format: Format, File: path(home)}
	f, err := load(listing.File)
	if err != nil {
		return listing, err
	}
	for _, s := range all {
		entry := Entry{Name: s.name, Kind: "money", Default: s.standard, Value: s.standard, Source: "default",
			Allowed: s.allowed, Widens: s.widens != ""}
		if e, set := f.entries[s.name]; set {
			entry.Value, entry.Source = e.value, "file"
		}
		listing.Settings = append(listing.Settings, entry)
	}
	return listing, nil
}

// Check checks every value of the file.
func Check(home string) (Report, error) {
	report := Report{Format: Format, File: path(home), Problems: []Problem{}, Unknown: []string{}}
	f, err := load(report.File)
	if err != nil {
		return report, err
	}
	for _, s := range all {
		if e, set := f.entries[s.name]; set {
			if err := s.check(e.value); err != nil {
				report.Problems = append(report.Problems, Problem{s.name, "file", err.Error()})
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(f.entries)) {
		if _, err := find(name); err != nil {
			report.Unknown = append(report.Unknown, name)
		}
	}
	return report, nil
}

// A Change is one value that was checked and is not written yet.
type Change struct {
	Name, Value string
	// Widens says what the setting widens: a person has to agree to such a
	// change.
	Widens string
	path   string
	unset  bool
	// Line is what an unset removes, a comment on that line with it.
	Line string
}

// Prepare checks a value and writes nothing.
func Prepare(home, name, value string) (Change, error) {
	s, err := find(name)
	if err != nil {
		return Change{}, err
	}
	if err := s.check(value); err != nil {
		return Change{}, err
	}
	c := Change{Name: name, Value: value, Widens: s.widens, path: path(home)}
	// What would stop the write is found now, before anyone is asked.
	if _, _, err := c.next(); err != nil {
		return Change{}, err
	}
	return c, nil
}

// Unset checks that a setting can be taken out of the file and writes nothing.
// set is false when the file does not set it.
func Unset(home, name string) (change Change, set bool, err error) {
	s, err := find(name)
	if err != nil {
		return Change{}, false, err
	}
	c := Change{Name: name, Widens: s.widens, path: path(home), unset: true}
	f, err := load(c.path)
	if err != nil {
		return Change{}, false, err
	}
	if _, set = f.entries[name]; !set {
		return c, false, nil
	}
	c.Line = f.line(name)
	if _, _, err := c.next(); err != nil {
		return Change{}, false, err
	}
	return c, true, nil
}

// next is the file the change writes, which for a link is where it leads, and
// what it then holds.
func (c Change) next() (string, []byte, error) {
	file, err := atomicfile.Target(c.path)
	if err != nil {
		return "", nil, err
	}
	f, err := load(file)
	if err != nil {
		return "", nil, err
	}
	if c.unset {
		data, err := f.unset(c.Name)
		return file, data, err
	}
	data, err := f.set(c.Name, c.Value)
	return file, data, err
}

// Write writes the change and returns the file.
func (c Change) Write() (string, error) {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return "", err
	}
	file, err := atomicfile.Target(c.path)
	if err != nil {
		return "", err
	}
	unlock, err := atomicfile.Lock(file)
	if err != nil {
		return "", err
	}
	defer unlock()
	file, data, err := c.next()
	if err != nil {
		return "", err
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(file); err == nil {
		mode = info.Mode().Perm()
	}
	return c.path, atomicfile.Write(file, data, mode)
}
