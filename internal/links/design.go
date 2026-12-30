package links

// The design of a project is changed by forma's commands, which make a change
// whole or not at all: `change read`, `try`, `apply` and `propose`.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// A designChange is what forma change try, apply and propose read.
type designChange struct {
	Graph string   `json:"graph,omitempty"` // the hash it was made for
	Name  string   `json:"name,omitempty"`
	Text  string   `json:"text,omitempty"` // why
	Undo  string   `json:"undo,omitempty"`
	Edits []Edit   `json:"edits,omitempty"`
	From  *stating `json:"from,omitempty"`
	Specs bool     `json:"specs,omitempty"` // written in the same commit
	Green *string  `json:"green,omitempty"` // the node asked about, "" for all
	// Message is that of the commit.
	Message string `json:"message,omitempty"`
}

// stating is a text that states what the edits add.
type stating struct {
	Text       string      `json:"text"`
	Statements []statement `json:"statements"`
}

// A designAnswer is what they answer.
type designAnswer struct {
	Forma        string          `json:"forma"`
	Version      int             `json:"version"`
	Graph        string          `json:"graph"`
	Applied      bool            `json:"applied"`
	Before       bool            `json:"before"`
	ChangedSince bool            `json:"changed_since"`
	Proposal     string          `json:"proposal"`
	Specs        []string        `json:"specs"`
	Green        json.RawMessage `json:"green"`
}

// A refusal is forma's when it has written nothing.
type refusal struct{ Kind, Why string }

func (r *refusal) Error() string { return r.Why }

// refusedBy is the refusal that out holds, nil when it holds none.
func refusedBy(out []byte) *refusal {
	var r struct {
		Refused string `json:"refused"`
		Why     string `json:"why"`
	}
	if json.Unmarshal(out, &r) != nil || r.Refused == "" {
		return nil
	}
	return &refusal{r.Refused, r.Why}
}

// design runs forma change try, apply or propose on the project.
func (t Tools) design(ctx context.Context, verb string, p Project, c designChange) (designAnswer, error) {
	var a designAnswer
	data, err := json.Marshal(c)
	if err != nil {
		return a, err
	}
	out, err := run(ctx, data, t.Forma, "change", verb, "--project", p.ID, "-")
	if no := refusedBy(out); no != nil {
		return a, no
	}
	if err != nil {
		return a, fmt.Errorf("forma change %s: %w", verb, err)
	}
	if json.Unmarshal(out, &a) != nil || a.Forma != "change" || a.Version != 1 || a.Graph == "" {
		return a, fmt.Errorf("unrecognized answer of forma change %s", verb)
	}
	return a, nil
}

// A readNode is a node of a design as forma change read gives it.
type readNode struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind"`
	Manifest json.RawMessage `json:"manifest"`
	Text     string          `json:"text"`
}

// homeOf is the environment in which forma knows the copy in folder as the only
// project of its home, with no repository.
func homeOf(folder string) []string {
	return append(slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "FORMA_HOME=") }),
		"FORMA_HOME="+filepath.Dir(filepath.Dir(folder)))
}

// nodes reads the design of a copy of p: what is committed there.
func (t Tools) nodes(ctx context.Context, p Project, folder string) ([]readNode, error) {
	out, err := tool.RunEnv(ctx, homeOf(folder), nil, t.Forma, "change", "read", "--project", p.ID)
	if no := refusedBy(out); no != nil {
		return nil, no
	}
	if err != nil {
		return nil, fmt.Errorf("forma change read: %w", err)
	}
	var r struct {
		Forma   string     `json:"forma"`
		Version int        `json:"version"`
		Nodes   []readNode `json:"nodes"`
	}
	if json.Unmarshal(out, &r) != nil || r.Forma != "change-read" || r.Version != 1 || r.Nodes == nil {
		return nil, errors.New("unrecognized answer of forma change read")
	}
	return r.Nodes, nil
}
