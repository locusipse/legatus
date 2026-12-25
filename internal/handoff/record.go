package handoff

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/atomicfile"
	"github.com/locusipse/legatus/internal/tool"
)

// Record is a plan a person approved.
type Record struct {
	// Approval is new with every approval.
	Approval string  `json:"approval"`
	Project  string  `json:"project"`
	Node     string  `json:"node"`
	Name     string  `json:"name"`
	Graph    string  `json:"graph"`
	Total    float64 `json:"max_cost_usd"` // as --max-cost gave it, or 0
	Builds   []Build `json:"builds"`
	Done     bool    `json:"done"`
}

// Limit is the most one run of each of the builds may cost.
func (r Record) Limit() float64 {
	sum := 0.0
	for _, b := range r.Builds {
		sum += b.MaxUSD
	}
	return sum
}

func (t Tools) file(project, node string) string {
	return filepath.Join(t.Home, "work", "handoff", tool.Digest([]string{project, node})[:32]+".json")
}

// Load is the plan approved for a node, or none.
func (t Tools) Load(project, node string) (Record, error) {
	var r Record
	data, err := os.ReadFile(t.file(project, node))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	// A damaged record is no record.
	if err == nil && json.Unmarshal(data, &r) != nil {
		r = Record{}
	}
	return r, err
}

// Save keeps a record.
func (t Tools) Save(r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	file := t.file(r.Project, r.Node)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, append(data, '\n'), 0o600)
}
