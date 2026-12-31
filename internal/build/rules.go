// Package build is what `lgs build` does without a model: the steps of its
// workflows. Forma says what the units of a design are and which of them are
// built; this package chooses their order, gives a builder and a judge their
// turns, runs the commands of the evals, commits each unit that passes to a
// branch of its own and gives Forma the results. A commit's trailers are the
// only record of what was built.
package build

import "github.com/locusipse/legatus/internal/build/rules"

// What is decided from data alone is package rules'; the names are kept here.
type (
	Eval   = rules.Eval
	Result = rules.Result
	Unit   = rules.Unit
	Built  = rules.Built

	Evidence = rules.Evidence
	Finding  = rules.Finding
	Draft    = rules.Draft
	second   = rules.Second

	Owed      = rules.Owed
	OwedPatch = rules.OwedPatch
	Did       = rules.Did
	Recorded  = rules.Recorded
	commit    = rules.Commit
	since     = rules.Since
	verdict   = rules.Verdict
	evidence  = rules.Proof
	goneUnit  = rules.GoneUnit
)

const (
	ByCommand = rules.ByCommand
	ByJudge   = rules.ByJudge
	NotRun    = rules.NotRun

	StatusPass = rules.StatusPass
	StatusFail = rules.StatusFail
	StatusSkip = rules.StatusSkip

	stateBuilt   = rules.StateBuilt
	stateChanged = rules.StateChanged
	stateUndone  = rules.StateUndone

	KindCode    = rules.KindCode
	KindDesign  = rules.KindDesign
	KindBetween = rules.KindBetween

	standsDown    = rules.StandsDown
	standsOpen    = rules.StandsOpen
	standsDecided = rules.StandsDecided

	changeOption = rules.ChangeOption

	maxTitle     = rules.MaxTitle
	maxFound     = rules.MaxFound
	maxEvidence  = rules.MaxEvidence
	maxEvidenced = rules.MaxEvidenced
	minQuote     = rules.MinQuote
	maxOptions   = rules.MaxOptions
	maxOption    = rules.MaxOption
	maxQuestion  = rules.MaxQuestion
	maxDrafted   = rules.MaxDrafted
	maxPatched   = rules.MaxPatched
	maxSaid      = rules.MaxSaid
)

var (
	Within = rules.Within
	Owns   = rules.Owns
	Hidden = rules.Hidden
	Order  = rules.Order
	Waves  = rules.Waves

	wordRune  = rules.WordRune
	judged    = rules.Judged
	quoted    = rules.Quoted
	designed  = rules.Designed
	keysOf    = rules.KeysOf
	held      = rules.Held
	patchable = rules.Patchable
	fixable   = rules.Fixable
	requiring = rules.Requiring

	identified   = rules.Identified
	lastID       = rules.LastID
	titled       = rules.Titled
	owedFindings = rules.OwedFindings
	over         = rules.Over
	besides      = rules.Besides
	owedPatches  = rules.OwedPatches

	reviewSaid = rules.ReviewSaid
	named      = rules.Named
	capped     = rules.Capped
	cut        = rules.Cut
	count      = rules.Count
)
