// Package service finds and stops the local services of one install:
// centuriond, Centurion Explorer, Planar Explorer and Forma's viewer.
//
// It finds them only by what the tools record or answer: centuriond's locks
// and its own status and stop commands, and the control socket a viewer
// listens on. It sends no signal to any process.
package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Service is one running service, or something that looks like one and
// could not be verified.
type Service struct {
	Tool  string // "centurion", "forma" or "planar"
	Name  string
	PID   int // 0 when unknown
	State string
	// Anyway is a command that stops it regardless of what it is doing.
	Anyway string
	// stop stops the service, or says why it was left running. It is nil
	// when there is no safe way to stop it.
	stop func(context.Context) error
}

// Set says where the services of one install are.
type Set struct {
	// Centurion is Centurion's home.
	Centurion string
	// CLI is the centurion program that asks the daemon, or "".
	CLI string
	// Viewers is the folder of the control sockets the launchers of an lgs
	// install give their viewers, or "".
	Viewers string
	// Sessions are folders where ctrn recorded the viewers it started.
	Sessions []string
	// Follow says that the install has lgs, which answers and stops a run.
	Follow bool
	// Holders says who may hold a daemon that a client holds, or "".
	Holders string
	// Ask asks the daemon that serves database for the runs that have not
	// ended, for when CLI cannot read them; nil asks nothing.
	Ask func(ctx context.Context, database string) ([]Run, error)
	// database is the one asked about when it is not the home's.
	database string
}

// List returns the services that run. It changes nothing.
func (s Set) List(ctx context.Context) ([]Service, error) {
	var errs []error
	viewers, err := s.viewers()
	errs = append(errs, err)
	for _, dir := range s.Sessions {
		found, err := sessions(dir)
		viewers = append(viewers, found...)
		errs = append(errs, err)
	}
	daemon, err := s.daemon(ctx)
	errs = append(errs, err)
	sort.SliceStable(viewers, func(i, j int) bool { return viewers[i].Name < viewers[j].Name })
	return append(viewers, daemon...), errors.Join(errs...)
}

// Stop stops the services of tool, or of every tool when tool is "": the
// viewers first, because an open one holds the daemon, then the daemon. A
// service that is busy, or cannot be verified or stopped, is left running and
// named in the error. It tells report about each service it stopped.
func (s Set) Stop(ctx context.Context, tool string, report func(Service)) error {
	services, listErr := s.List(ctx)
	errs := []error{listErr}
	for _, v := range services {
		if tool != "" && v.Tool != tool {
			continue
		}
		if v.stop == nil {
			errs = append(errs, fmt.Errorf("left %s running: %s", v.describe(), v.State))
			continue
		}
		if err := v.stop(ctx); err != nil {
			anyway := ""
			// A refusal that says what to do is not followed by the command
			// that stops regardless.
			if v.Anyway != "" && !errors.As(err, new(advised)) {
				anyway = "; to stop it anyway: " + v.Anyway
			}
			errs = append(errs, fmt.Errorf("left %s running: %w%s", v.describe(), err, anyway))
			continue
		}
		report(v)
	}
	s.removeStale()
	return errors.Join(errs...)
}

func (v Service) describe() string {
	if v.PID == 0 {
		return v.Name
	}
	return fmt.Sprintf("%s (pid %d)", v.Name, v.PID)
}

// Locked says whether a process holds an exclusive lock on the file at path.
// A missing file is not locked. It writes nothing.
func Locked(path string) (bool, error) {
	f, held, err := Share(path)
	if f != nil {
		f.Close()
	}
	return held, err
}

// Share takes a shared lock on the file at path, which keeps the exclusive
// lock of a daemon out until the file is closed. It says held, and returns no
// file, when another process has the exclusive lock. For a missing file it
// returns neither. It writes nothing.
func Share(path string) (f *os.File, held bool, err error) {
	f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("lock %s: %w", path, err)
	}
	return f, false, nil
}

// DatabaseSetting is [daemon] database of the config.toml of the Centurion
// home, as written there, or "".
func DatabaseSetting(home string) (string, error) {
	data, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return tomlString(string(data), "daemon", "database"), nil
}

// Database is the engine database of the Centurion home: [daemon] database
// of its config.toml, relative to the home, else data/centurion.db.
func Database(home string) (string, error) {
	db, err := DatabaseSetting(home)
	if err != nil {
		return "", err
	}
	if db == "" {
		db = filepath.Join("data", "centurion.db")
	}
	if !filepath.IsAbs(db) {
		db = filepath.Join(home, db)
	}
	return filepath.Clean(db), nil
}

// tomlString reads a quoted value of key in [table], in the part of TOML
// Centurion's own reader takes: one key or table header on a line.
func tomlString(text, table, key string) string {
	in := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			name, _, _ := strings.Cut(line, "#")
			in = strings.Trim(name, "[] \t") == table
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !in || !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" || (v[0] != '"' && v[0] != '\'') {
			return ""
		}
		end := strings.IndexByte(v[1:], v[0])
		if end < 0 {
			return ""
		}
		return v[1 : end+1]
	}
	return ""
}
