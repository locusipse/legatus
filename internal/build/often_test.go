package build

import "testing"

// Four units that do not require each other, with one command: each is tried
// once, three, two and one run again as each is committed on the others, and
// three run once more on the finished branch.
func TestHowOftenACommandRuns(t *testing.T) {
	var wave []*Unit
	for _, name := range []string{"a", "b", "c", "d"} {
		u := &Unit{}
		u.Unit, u.Repository = name, "desk"
		u.Evals = []Eval{{ID: name, Method: ByCommand, Commands: [][]string{{"make", "test"}}}}
		wave = append(wave, u)
	}
	x := &step{}
	got := x.often([][]*Unit{wave}, nil, func(Eval) bool { return true })
	if got["make test"] != 13 {
		t.Fatal(got)
	}
}
