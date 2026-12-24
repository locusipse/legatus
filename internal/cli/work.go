package cli

import (
	"context"
	"os"

	"github.com/locusipse/legatus/internal/run"
)

// views words each kind of work for the run screen, by workflow name.
var views = map[string]run.View{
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
