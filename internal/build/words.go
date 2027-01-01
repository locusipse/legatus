package build

// Evals as a person reads them: by what they say, not by their number.

import (
	"context"
	"strings"

	"github.com/locusipse/legatus/internal/tool"
)

// maxUnownedSaid is how much of an eval that no build runs is said, so that the
// question reaches its cost.
const maxUnownedSaid = 120

// unownedHelps says how an eval that no build runs comes to be checked. It is
// short: the question should fit its screen.
func unownedHelps(project string) string {
	return "(To make one a part's check: 'lgs forma drop -h', then 'lgs forma intake --project " + Word(project) + "'.)"
}

// unowned are the evals of ids, each with the node it is of and its words, as
// forma holds them in the project's folder. One that cannot be read keeps its
// number.
func (t Tools) unowned(ctx context.Context, folder string, ids []string) []string {
	said, asked := map[string]string{}, map[string]bool{}
	out := []string{}
	for _, id := range ids {
		node, _, _ := strings.Cut(id, ":")
		if !asked[node] {
			asked[node] = true
			var got struct {
				Node  Node `json:"node"`
				Evals []struct {
					ID   string `json:"id"`
					Text string `json:"text"`
				} `json:"evals"`
			}
			if t.ask(ctx, &got, "query", folder, "evals", node) == nil {
				for _, e := range got.Evals {
					if e.Text != "" {
						said[e.ID] = tool.Line(got.Node.Name+": "+e.Text, maxUnownedSaid)
					}
				}
			}
		}
		if line, ok := said[id]; ok {
			out = append(out, line)
		} else {
			out = append(out, id)
		}
	}
	return out
}

// inWords is an eval by what it says, or by its number when it says nothing.
func inWords(e Eval) string {
	if e.Text == "" {
		return e.ID
	}
	return tool.Quoted(e.Text)
}
