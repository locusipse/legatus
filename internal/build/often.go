package build

import "slices"

// atOnce is how many units of a stage are built at the same time, unless the
// build workflow's option says fewer.
const atOnce = 4

// often is about how many times each command runs, by the shown words of it: once
// for an eval when its unit is built; again for each unit of the same repository
// that was committed since; and once at the end, on the finished branch, for
// every unit built before its last commit. A unit that fails, and a patch, add
// to it. built are those built before this plan, and counts says whether an
// eval is run at all.
func (x *step) often(waves [][]*Unit, built []*Unit, counts func(Eval) bool) map[string]int {
	out, units := map[string]int{}, map[string]*Unit{}
	add := func(u *Unit, n int) {
		for _, e := range slices.Concat(u.Evals, u.Shared) {
			if !counts(e) {
				continue
			}
			for _, argv := range e.Commands {
				out[shown(argv)] += n
			}
		}
	}
	last := map[string]*Unit{}
	for _, wave := range waves {
		for _, u := range wave {
			units[u.Unit], last[u.Repository] = u, u
		}
	}
	for _, stage := range x.stages(waves) {
		// The batches of a stage that work in a repository at the same time.
		beside := map[string]int{}
		for _, batch := range stage {
			if len(batch) == 0 {
				continue
			}
			repository := batch[0].Repository
			for _, u := range batch {
				add(units[u.Unit], 1+beside[repository]%atOnce)
			}
			beside[repository]++
		}
	}
	for _, u := range units {
		if last[u.Repository] != u {
			add(u, 1)
		}
	}
	for _, u := range built {
		add(u, 1)
	}
	return out
}
