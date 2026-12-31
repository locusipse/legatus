package build

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/links"
	"github.com/locusipse/legatus/internal/tool"
)

// Owes is what the branches owe after the review prior, which is nil when none
// counts. spans are what is not merged, did what the recorded runs did, and
// asked what Forma holds of what was asked before.
func (a Answer) Owes(ctx context.Context, prior *Recorded, spans []Span, did []Did, asked []links.Asked) (Owed, error) {
	var owed Owed
	var failed error
	repositories := map[string]Repository{}
	tips, heads := map[string]string{}, map[string]string{}
	for _, r := range a.Repositories {
		if r.Path == "" || r.Problem != "" || r.Head == "" {
			continue
		}
		repositories[r.Name], tips[r.Name], heads[r.Name] = r, r.Base, r.Head
	}
	unmerged := map[string]bool{}
	for _, s := range spans {
		tips[s.Repository], heads[s.Repository], unmerged[s.Repository] = s.Tip, s.From, true
	}
	// Whether in holds of. A commit of a clone that is gone is in no history.
	has := func(repository, of, in string) bool {
		dir := repositories[repository].Path
		if dir == "" || !objectName.MatchString(of) || !objectName.MatchString(in) || !there(ctx, dir, of) || !there(ctx, dir, in) {
			return false
		}
		ok, err := contained(ctx, dir, of, in)
		if err != nil {
			failed = err
		}
		return ok
	}
	// Merged is what the history that was checked out before the branch holds.
	landed := func(repository, of string) bool { return has(repository, of, heads[repository]) }
	merged := map[string]bool{}
	logs := map[string][]commit{}
	for _, u := range a.Units {
		merged[u.Unit] = u.Built.Commit != "" && landed(u.Repository, u.Built.Commit)
		name := u.Repository
		if tip := tips[name]; u.Built.Holds() && logs[name] == nil && objectName.MatchString(tip) {
			log, err := commits(ctx, repositories[name].Path, "", tip)
			if err != nil {
				return owed, err
			}
			logs[name] = log
		}
	}
	if prior != nil {
		history := map[string]since{}
		for name := range repositories {
			then, tip := prior.Tips[name], tips[name]
			if then == "" {
				then = prior.Seen[name]
			}
			// Of a merged repository that the review did not see, nothing is known.
			if then == "" && !unmerged[name] {
				continue
			}
			var after since
			if then != tip {
				if !has(name, then, tip) {
					after.Rewritten = true
				} else {
					var err error
					if after.Commits, err = commits(ctx, repositories[name].Path, then, tip); err != nil {
						return owed, err
					}
				}
			}
			history[name] = after
		}
		owed.Stays, owed.Asked = owedFindings(identified(prior.Findings), prior.Keys, a.Units, merged, history, unmerged)
	}
	owed.Decided(a.Units, merged, asked)
	owed.Patches = owedPatches(a.Units, logs, did, merged, has, landed)
	return owed, failed
}

// Of says whether tips are of the work on the branches of spans: one of them was
// never merged into what is checked out, or is gone, as after a rewrite.
func (a Answer) Of(ctx context.Context, tips map[string]string, spans []Span) (bool, error) {
	for _, s := range spans {
		tip := tips[s.Repository]
		i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == s.Repository })
		if tip == "" || i < 0 {
			continue
		}
		dir := a.Repositories[i].Path
		if !objectName.MatchString(tip) || !there(ctx, dir, tip) {
			return true, nil
		}
		if merged, err := contained(ctx, dir, tip, s.From); err != nil || !merged {
			return !merged, err
		}
	}
	return false, nil
}

// There reports whether a repository holds the commit that on names of it.
func (a Answer) There(ctx context.Context, repository string, on map[string]string) bool {
	i := slices.IndexFunc(a.Repositories, func(r Repository) bool { return r.Name == repository })
	return i >= 0 && objectName.MatchString(on[repository]) && there(ctx, a.Repositories[i].Path, on[repository])
}

// there reports whether a repository holds a commit.
func there(ctx context.Context, dir, hash string) bool {
	_, err := tool.GitRead(ctx, dir, nil, "--no-replace-objects", "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

// commits are those of from..to, newest first, as their messages say them. With
// no from they are all of to's that name a unit.
func commits(ctx context.Context, dir, from, to string) ([]commit, error) {
	args := []string{"--no-replace-objects", "log", "-z", "--topo-order", "--format=%H%n%B"}
	if from != "" {
		args = append(args, from+".."+to)
	} else {
		args = append(args, "--grep=^"+unitTrailer, to)
	}
	log, err := tool.GitRead(ctx, dir, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("read %s: git log: %w", tool.Quoted(dir), err)
	}
	var out []commit
	for _, entry := range strings.Split(string(log), "\x00") {
		lines := strings.Split(entry, "\n")
		if lines[0] == "" {
			continue
		}
		c := commit{Hash: lines[0]}
		for _, line := range lines[1:] {
			if v, ok := strings.CutPrefix(line, unitTrailer); ok {
				c.Unit = v
			} else if v, ok := strings.CutPrefix(line, keyTrailer); ok {
				c.Key = v
			} else if v, ok := strings.CutPrefix(line, findingTrailer); ok {
				c.Findings = append(c.Findings, v)
			}
		}
		out = append(out, c)
	}
	return out, nil
}
