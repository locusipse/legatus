package links

// For runs that an earlier lgs left open: see internal/cli/legacy.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// maxStepInput is what centurion.check@1 gives a command on stdin.
const maxStepInput = 1 << 20

// Step runs one step of a run: it reads a JSON object from in and writes one
// to out. The workflows in workflows/ are the only callers.
func (t Tools) Step(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	input, err := io.ReadAll(io.LimitReader(in, maxStepInput))
	if err != nil {
		return err
	}
	var answer any
	switch name {
	case "repair-read":
		var x struct {
			Projects []string `json:"projects"`
		}
		if err = json.Unmarshal(input, &x); err == nil {
			answer, err = t.Broken(ctx, x.Projects)
		}
	case "repair-check", "repair-apply":
		var x Proposal
		if err = json.Unmarshal(input, &x); err != nil {
			break
		}
		if name == "repair-check" {
			answer, err = t.CheckRepair(ctx, x)
		} else {
			answer, err = t.Repair(ctx, x)
		}
	case "catch-up-read":
		var x struct {
			Project string `json:"project"`
		}
		if err = json.Unmarshal(input, &x); err == nil {
			answer, err = t.Behind(ctx, x.Project)
		}
	case "catch-up-check", "catch-up-apply":
		var x Draft
		if err = json.Unmarshal(input, &x); err != nil {
			break
		}
		if name == "catch-up-check" {
			answer, err = t.CheckCatchUp(ctx, x)
		} else {
			answer, err = t.CatchUp(ctx, x)
		}
	default:
		return fmt.Errorf("there is no step %q", name)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(answer)
}
