package cli

// A run of Centurion has an empty home. What its steps need of the person's is
// found here, by the command they type, and goes with the run's input: where
// the tools are kept, and what git says of who commits. No home, configuration
// or credential of theirs does.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/handoff"
	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/tool"
)

// stepEnv are the settings a step of a run is given. The workflows' grants
// list the same names.
var stepEnv = []string{"PATH", "TMPDIR", "LEGATUS_HOME", "FORMA_HOME", "PLANAR_HOME", tool.GitSettingsVar}

// environment is the settings a run's steps are given: those of names that are
// set here, the homes, and what git says for the folders they commit in.
func environment(ctx context.Context, dir string, names []string, folders ...string) (map[string]string, error) {
	env := map[string]string{}
	for _, name := range names {
		if v, ok := os.LookupEnv(name); ok {
			env[name] = v
		}
	}
	env[home.Env] = dir
	// forma keeps the projects, and planar their registry.
	for _, name := range []string{"forma", "planar"} {
		t, _ := home.Lookup(name)
		h, err := toolHome(dir, t)
		if err != nil {
			return nil, fmt.Errorf("find %s's home: %w", name, err)
		}
		env[t.Setting] = h
	}
	git, err := tool.ReadGitSettings(ctx, folders...)
	env[tool.GitSettingsVar] = git
	return env, err
}

// toolHome is the home a tool uses from here: the one that is set, else the
// one the install's launchers set, else the tool's own in the person's home.
func toolHome(dir string, t home.Tool) (string, error) {
	if h := os.Getenv(t.Setting); h != "" {
		return filepath.Abs(h)
	}
	if _, err := manifest.Read(dir); err == nil {
		return filepath.Join(dir, t.Name), nil
	}
	u, err := os.UserHomeDir()
	return filepath.Join(u, t.Default), err
}

// stepGit gives a step's git the settings the run holds. The dry run's worker
// takes none: nothing of the person's reaches what it runs.
func stepGit(step string) (release func(), err error) {
	given := os.Getenv(tool.GitSettingsVar)
	if given == "" || step == handoff.Worker {
		return func() {}, nil
	}
	return tool.UseGitSettings(given)
}
