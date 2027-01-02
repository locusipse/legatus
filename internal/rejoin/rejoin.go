// Package rejoin asks Centurion about a home that was moved or copied: whether
// its store belongs to the database beside it, which runs are unfinished, and
// to join the two again.
package rejoin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/locusipse/legatus/internal/textual"
)

const (
	format = "centurion.db-rejoin.v1"
	wait   = time.Minute
)

// ErrNotEngine is that of a database that is not one of the engine.
var ErrNotEngine = errors.New("not a database of the engine")

// Elsewhere is the state of a store that names another database.
const Elsewhere = "other_database"

// Belongs is the state of a store that names the database beside it.
const Belongs = "belongs"

// HeldElsewhere is the refusal of a database that something holds at the place
// the store remembers.
const HeldElsewhere = "old_in_use"

// Report is what Centurion says of one database.
type Report struct {
	Format     string  `json:"format"`
	Remembered string  `json:"remembered"`
	State      string  `json:"state"`
	Refusal    *Reason `json:"refusal"`
	Unfinished []Run   `json:"unfinished"`
	// Shared are the runs unfinished here that the other database holds too.
	Shared []Shared `json:"shared"`
	// Uncompared is how many unfinished runs here there was nothing to compare
	// with at the other database's path.
	Uncompared int `json:"uncompared_runs"`
}

// SharedRuns is the refusal of runs that could be worked on in both homes.
const SharedRuns = "shared_runs"

// Shared is a run that both databases hold.
type Shared struct {
	ID        string `json:"id"`
	Workflow  string `json:"workflow"`
	Version   int    `json:"version"`
	Principal string `json:"principal"`
	Here      string `json:"here"`
	There     string `json:"there"`
}

// Reason is why Centurion refuses, in its own words.
type Reason struct{ Code, Message string }

// Run is a run that has not ended.
type Run struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Principal string `json:"principal"`
}

// Lines are Centurion's words, fit for a terminal.
func (r *Reason) Lines() string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(r.Message), "\n") {
		out = append(out, textual.Line(l, 600))
	}
	return strings.Join(out, "\n  ")
}

// Offered says whether the centurion at program has the command.
func Offered(ctx context.Context, program, home string) bool {
	out, err := command(ctx, program, home, "db", "--help")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == "rejoin" {
			return true
		}
	}
	return false
}

// Check asks about database and changes nothing.
func Check(ctx context.Context, program, home, database string) (Report, error) {
	return ask(ctx, program, home, database, "db", "rejoin", "--check")
}

// Join makes the store belong to database, unless the report holds a refusal.
func Join(ctx context.Context, program, home, database string) (Report, error) {
	return ask(ctx, program, home, database, "db", "rejoin")
}

func ask(ctx context.Context, program, home, database string, words ...string) (Report, error) {
	out, err := command(ctx, program, home, append([]string{"--database", database, "--daemon", "never", "--json"}, words...)...)
	var r Report
	// A refusal exits 1 and still answers.
	if json.Unmarshal(out, &r) == nil && r.Format == format && (err == nil || r.Refusal != nil) {
		return r, nil
	}
	switch {
	case err == nil:
		err = errors.New("its answer cannot be read")
	case strings.Contains(err.Error(), "error: not_engine_database:"):
		return Report{}, ErrNotEngine
	}
	return Report{}, fmt.Errorf("%s %s: %w", program, strings.Join(words, " "), err)
}

// command runs centurion with no CENTURION_ setting but the home, so that the
// store is the one beside the database.
func command(ctx context.Context, program, home string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CENTURION_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "CENTURION_HOME="+home)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("%w %s", err, textual.Line(strings.TrimSpace(string(exit.Stderr)), 400))
	}
	return out, err
}
