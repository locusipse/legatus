package onboard

// Legatus starts each extraction that was chosen, one after another, and does
// none of its work.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"syscall"

	"github.com/locusipse/legatus/internal/tool"
)

// Command is how to start the extraction by hand.
func (e Extraction) Command() []string {
	return []string{"extract", "--max-cost", strconv.FormatFloat(e.USD, 'f', 2, 64), e.ID}
}

// The exit codes of forma extract that say more than "it failed".
const (
	extractUnavailable = 3 // nothing was changed
	extractWaiting     = 4 // it waits for an answer
)

// fit lowers the pending shares so that together they are at most limit, each
// by the same part, and says what that changed. One left below LeastUSD is
// taken off.
func fit(list []Extraction, limit float64) ([]Extraction, []string) {
	cents := func(usd float64) float64 { return math.Floor(usd*100 + 1e-6) }
	total, most := 0.0, math.Max(0, cents(limit))
	for _, e := range list {
		if e.State == Pending {
			total += cents(e.USD)
		}
	}
	if total <= most {
		return list, nil
	}
	out := []Extraction{}
	said := []string{fmt.Sprintf("the shares of the extractions were lowered so that together they are at most %.2f USD", most/100)}
	for _, e := range list {
		if e.State == Pending {
			e.USD = math.Floor(cents(e.USD)*most/total) / 100
			if e.USD < LeastUSD {
				note := fmt.Sprintf("the limit leaves nothing to extract %s with: it is only registered", tool.Quoted(e.Name))
				if e.ID != "" {
					note += "; to extract it: lgts forma extract " + e.ID
				}
				said = append(said, note)
				continue
			}
		}
		out = append(out, e)
	}
	return out, said
}

// Cap holds what is still to be extracted for folder to limit in all, and says
// what that changed.
func (t Tools) Cap(ctx context.Context, folder string, limit float64) (said []string, err error) {
	err = t.exclusive(ctx, func(context.Context) error {
		record, err := t.Load(folder)
		if err != nil {
			return err
		}
		if record.Extract, said = fit(record.Extract, limit); said == nil {
			return nil
		}
		// A plan carried out again keeps the lower limit.
		record.Choice.Max = math.Min(record.Choice.Max, record.Spent+limit)
		return t.Save(record)
	})
	return said, err
}

// ErrExtracting is another process starting the extractions of a folder.
var ErrExtracting = errors.New("another 'lgts .' is running the extractions of this folder")

// Extract starts each pending extraction of folder with run, which gives the
// exit code of `forma` with those arguments; run answering an error ends it.
// say reports to the person. It returns the names of those that failed.
func (t Tools) Extract(ctx context.Context, folder string, run func(args []string) (int, error), say func(string, ...any)) ([]string, error) {
	lock, err := os.OpenFile(t.file(folder)+".extract.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, ErrExtracting
	}
	var failed []string
	for {
		var next *Extraction
		// The record is changed under the lock of what changes it.
		err := t.exclusive(ctx, func(context.Context) error {
			record, err := t.Load(folder)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(record.Extract, func(e Extraction) bool { return e.State == Pending && e.ID != "" })
			if i < 0 {
				return nil
			}
			e := record.Extract[i]
			next = &e
			record.Extract[i].State = Started
			record.Ran = append(record.Ran, e.ID)
			return t.Save(record)
		})
		if err != nil || next == nil {
			return failed, err
		}
		say("extracting %s, with at most %.2f USD", tool.Quoted(next.Name), next.USD)
		code, err := run(next.Command())
		if err != nil {
			return failed, err
		}
		switch code {
		case extractUnavailable:
			// It spent nothing and stays chosen.
			err := t.settle(ctx, folder, next.ID, Pending)
			return append(failed, next.Name), errors.Join(err, fmt.Errorf("forma extract cannot run here; run 'lgts .' again once it can"))
		case extractWaiting:
			say("the extraction of %s waits for an answer", tool.Quoted(next.Name))
		case 0:
		default:
			failed = append(failed, next.Name)
			say("the extraction of %s did not end well; to try again: lgts forma extract %s", tool.Quoted(next.Name), next.ID)
		}
		if err := t.settle(ctx, folder, next.ID, ""); err != nil {
			return failed, err
		}
	}
}

// settle sets the state of a started extraction, or takes it off the record.
// One that a plan approved since has chosen again stays.
func (t Tools) settle(ctx context.Context, folder, id, state string) error {
	return t.exclusive(ctx, func(context.Context) error {
		record, err := t.Load(folder)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(record.Extract, func(e Extraction) bool { return e.ID == id && e.State == Started })
		if i < 0 {
			return nil
		}
		if state == "" {
			record.Extract = slices.Delete(record.Extract, i, i+1)
		} else {
			record.Extract[i].State = state
			record.Ran = slices.DeleteFunc(record.Ran, func(ran string) bool { return ran == id })
		}
		return t.Save(record)
	})
}
