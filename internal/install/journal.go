package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/manifest"
)

// journalName is the file in the home that says what a switch may put there.
// It is written before the first change and removed once manifest.json records
// the result, so a later run takes what a killed run left as its own.
const journalName = ".switch.json"

type journal struct {
	Shares    map[string][]string `json:"shares"`    // share/ name to checksums of its content
	Launchers map[string][]string `json:"launchers"` // bin/ name to checksums
	Programs  []string            `json:"programs"`  // checksums of bin/lgs
	// Centurions are the versions of Centurion the switches were to.
	Centurions []string `json:"centurions,omitempty"`
}

// readJournal returns what interrupted switches left to take over; it is
// empty after a run that ended.
func (in *Installer) readJournal() (journal, error) {
	var j journal
	p := in.path(journalName)
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	if err := json.Unmarshal(data, &j); err != nil {
		return journal{}, fmt.Errorf("parse %s: %w", p, err)
	}
	maps.DeleteFunc(j.Shares, func(n string, _ []string) bool { return !plainName(n) })
	return j, nil
}

// with returns j and what this switch will put in the home. The share/
// entries are staged by then.
func (j journal) with(p *plan, program string) (journal, error) {
	out := journal{Shares: map[string][]string{}, Launchers: map[string][]string{}, Programs: slices.Clone(j.Programs), Centurions: slices.Clone(j.Centurions)}
	for n, sums := range j.Shares {
		out.Shares[n] = slices.Clone(sums)
	}
	for n, sums := range j.Launchers {
		out.Launchers[n] = slices.Clone(sums)
	}
	for _, c := range sortedKeys(p.shares) {
		for _, n := range p.shares[c] {
			sum, err := treeDigest(filepath.Join(p.shareDir, "."+n+".new"))
			if err != nil {
				return journal{}, err
			}
			if !slices.Contains(out.Shares[n], sum) {
				out.Shares[n] = append(out.Shares[n], sum)
			}
		}
	}
	for n, content := range p.launchers {
		if sum := digest(content); !slices.Contains(out.Launchers[n], sum) {
			out.Launchers[n] = append(out.Launchers[n], sum)
		}
	}
	if !slices.Contains(out.Programs, program) {
		out.Programs = append(out.Programs, program)
	}
	return out, nil
}

func (in *Installer) writeJournal(j journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("encode %s: %w", journalName, err)
	}
	return atomicfile.Write(in.path(journalName), data, 0o644)
}

// ourLauncher says whether sum is a launcher recorded for name.
func (j journal) ourLauncher(name, sum string, m manifest.Manifest) bool {
	return sum == m.Launchers[name] || slices.Contains(j.Launchers[name], sum)
}

func (j journal) ourProgram(sum string, m manifest.Manifest) bool {
	return sum == m.ProgramSHA256 || slices.Contains(j.Programs, sum)
}

// ourShare says whether what is at p, in share/ under name, is what a switch
// recorded that it would put there.
func (j journal) ourShare(name, p string) bool {
	sum, err := treeDigest(p)
	return err == nil && slices.Contains(j.Shares[name], sum)
}

func plainName(n string) bool {
	return n != "" && n != "." && n != ".." && filepath.Base(n) == n
}

// ownFolders are the folders of the home whose contents are removed whole.
var ownFolders = []string{"share", "versions", copiesDir}

// foreignFolder says whether name in the home exists and is not a real
// folder, such as a link to one. Nothing in it is the installer's.
func (in *Installer) foreignFolder(name string) bool {
	st, err := os.Lstat(in.path(name))
	return err == nil && !st.IsDir()
}
