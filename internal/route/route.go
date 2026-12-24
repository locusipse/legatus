// Package route passes a command to a tool: lgts replaces itself with the
// tool, so arguments, standard streams, signals and the exit code are the
// tool's own.
package route

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/locusipse/legatus/internal/manifest"
)

// ErrNotFound means the tool is neither installed nor on PATH.
var ErrNotFound = errors.New("not installed")

// Find returns the program that runs the tool name: the launcher of the
// install in home, else the first one on PATH that is not self, the running
// program.
func Find(home, self, name string) (string, error) {
	launcher := filepath.Join(home, "bin", name)
	_, err := manifest.Read(home)
	if err == nil {
		if !isProgram(launcher) {
			return "", fmt.Errorf("%s is missing from the install; run 'lgts install' to put it back", launcher)
		}
		return launcher, nil
	}
	if !errors.Is(err, manifest.ErrNotInstalled) {
		return "", err
	}
	mine, err := os.Stat(self)
	if err != nil {
		return "", fmt.Errorf("find the running program: %w", err)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		// A relative entry would run whatever the current folder holds, and
		// this home's launchers lead nowhere without an install.
		if !filepath.IsAbs(dir) || filepath.Clean(dir) == filepath.Join(home, "bin") {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && isProgram(p) && !os.SameFile(st, mine) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s is %w and not on PATH; run 'lgts install' to install it", name, ErrNotFound)
}

// Exec replaces this process with program, which gets args as they are. It
// returns only when it fails.
func Exec(program, name string, args []string) error {
	err := syscall.Exec(program, append([]string{name}, args...), os.Environ())
	return fmt.Errorf("run %s: %w", program, err)
}

func isProgram(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}
