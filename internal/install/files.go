package install

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/fetch"
)

// fileMarks maps each file and link under root, by its slash-separated path,
// to its checksum or target.
func fileMarks(root string) (map[string]string, error) {
	marks := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == completeName || rel == filesName {
			return nil
		}
		mark, err := fileMark(p)
		marks[filepath.ToSlash(rel)] = mark
		return err
	})
	return marks, err
}

// treeDigest is one checksum for the files and links under root.
func treeDigest(root string) (string, error) {
	marks, err := fileMarks(root)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(marks)
	if err != nil {
		return "", err
	}
	return digest(data), nil
}

func fileMark(p string) (string, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	switch {
	case st.Mode()&fs.ModeSymlink != 0:
		t, err := os.Readlink(p)
		return "link:" + t, err
	case st.Mode().IsRegular():
		sum, err := fetch.SHA256(p)
		return "sha256:" + sum, err
	}
	return "", fmt.Errorf("%s is not a regular file or link", p)
}

// writeFiles records what an unpacked release holds.
func writeFiles(root string) error {
	marks, err := fileMarks(root)
	if err != nil {
		return err
	}
	data, err := json.Marshal(marks)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(root, filesName), data, 0o644)
}

func readFiles(root string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(root, filesName))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	var marks map[string]string
	if err := json.Unmarshal(data, &marks); err != nil {
		return nil, fmt.Errorf("parse %s: %w", f.Name(), err)
	}
	return marks, nil
}

// verifyFiles compares an unpacked release with what was recorded when it
// was unpacked. Files added since are ignored.
func verifyFiles(root string) []string {
	marks, err := readFiles(root)
	if err != nil {
		return []string{err.Error()}
	}
	if len(marks) == 0 {
		return []string{filepath.Join(root, filesName) + " lists nothing"}
	}
	var problems []string
	for rel, want := range marks {
		p := filepath.Join(root, filepath.FromSlash(rel))
		got, err := fileMark(p)
		switch {
		case err != nil:
			problems = append(problems, err.Error())
		case got != want:
			problems = append(problems, p+" differs from the release")
		}
	}
	sort.Strings(problems)
	return problems
}
