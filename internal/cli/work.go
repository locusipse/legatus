package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/locusipse/legatus/internal/build"
	"github.com/locusipse/legatus/internal/run"
)

// views words each kind of work for the run screen, by workflow name.
var views = map[string]run.View{
	onboardWork: {Step: makingWords(stepWords(map[string]string{
		"read": "reading the repositories", "propose-": "a model is grouping them into projects",
		"check-": "checking the proposal", "select-": "reading your choice", "apply": "making the projects",
	}))},
	build.Workflow: {Step: stepWords(map[string]string{
		"plan": "reading the design and the repositories", "rehearse": "rehearsing the build against stand-ins",
		"stage-": "building and checking units", "review": "reviewing the branch", "record": "recording the results", "clean": "removing the worktrees",
	}), Working: build.Working, Command: build.Command, Stop: "lgs build --stop"},
	assessWork: {Step: stepWords(map[string]string{
		"read": "reading the build files", "draft-": "a model is drafting the profile",
		"check-": "checking the draft", "write": "writing the profile",
	})},
	repairWork: {Step: stepWords(map[string]string{
		"read": "reading the projects", "propose-": "a model is proposing what replaces it",
		"check-": "checking the proposal", "apply-": "changing the link",
	})},
	catchUpWork: {Step: stepWords(map[string]string{
		"read": "reading the projects", "draft-": "a model is drafting the fixes",
		"check-": "checking the change", "apply": "applying the change",
	})},
}

// work starts and follows work that Centurion runs.
func (a *app) work() (*run.Client, error) {
	self, dir, err := locate()
	if err != nil {
		return nil, err
	}
	return &run.Client{
		Home: dir, Self: self, Version: a.version,
		In: os.Stdin, Out: a.stdout, Say: a.say, Views: views,
	}, nil
}

func (a *app) follow(ctx context.Context, args *followArgs) error {
	c, err := a.work()
	if err != nil {
		return err
	}
	if args.Stop {
		return c.Cancel(ctx, args.Run)
	}
	return c.Follow(ctx, args.Run)
}

// makingWords adds how far the plan is carried out: after its first, the key
// of a step that does it is
// "apply-<step>-<made>-<of>-<requirements noted>-<of>".
func makingWords(words func(string) string) func(string) string {
	return func(key string) string {
		if p := strings.Split(key, "-"); len(p) == 6 && p[0] == "apply" {
			said := fmt.Sprintf("%s: %s of %s made", words(key), p[2], p[3])
			if p[5] != "0" {
				said += fmt.Sprintf(", %s of %s requirements noted", p[4], p[5])
			}
			return said
		}
		return words(key)
	}
}
