package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/route"
	"github.com/locusipse/legatus/internal/run"
	"github.com/locusipse/legatus/internal/tool"
)

const (
	// repairWork and catchUpWork are workflows of an earlier lgs, of which a
	// run may still be open: see legacy.go.
	repairWork  = "legatus/repair"
	catchUpWork = "legatus/catch-up"

	// What a turn of a workflow may cost, and the least one is started with.
	turnUSD  = 1.0
	leastUSD = 0.05
)

// tools finds the programs the work on links asks. planar may be missing.
func tools() (links.Tools, error) {
	self, dir, err := locate()
	if err != nil {
		return links.Tools{}, err
	}
	forma, err := route.Find(dir, self, "forma")
	if err != nil {
		return links.Tools{}, &run.Error{Code: run.ExitNoTool, Message: err.Error()}
	}
	planar, err := route.Find(dir, self, "planar")
	if errors.Is(err, route.ErrNotFound) {
		planar, err = "", nil
	}
	return links.Tools{Forma: forma, Planar: planar, Home: dir}, err
}

// usd reads a --max-cost, and takes at most most of it.
func usd(flag string, most float64) (float64, error) {
	v, err := strconv.ParseFloat(flag, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < leastUSD {
		return 0, fmt.Errorf("%w: --max-cost takes US dollars, at least %.2f", errUsage, leastUSD)
	}
	return math.Min(v, most), nil
}

// needChange is forma's commands that change a design whole or not at all.
var needChange = run.Need{Tool: "forma", Args: []string{"change", "apply", "-h"}}

// tellPutBack has the person told when forma, on its way to something else,
// puts back a change that was cut short.
func (a *app) tellPutBack(ctx context.Context) context.Context {
	var mu sync.Mutex
	said := map[string]bool{}
	return tool.Telling(ctx, func(line string) {
		mu.Lock()
		defer mu.Unlock()
		note, forma := strings.CutPrefix(line, "forma: ")
		if forma && strings.HasPrefix(note, "a change in ") && strings.Contains(note, " was cut short: ") && !said[note] {
			said[note] = true
			a.say("%s", note)
		}
	})
}

// stepWords words the step of a run by the start of its key.
func stepWords(words map[string]string) func(string) string {
	return func(key string) string {
		for start, w := range words {
			if strings.HasPrefix(key, start) {
				return w
			}
		}
		return ""
	}
}
