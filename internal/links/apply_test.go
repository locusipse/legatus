//go:build darwin || linux

package links

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stand is a stand-in for forma over two real repositories: app, which links
// to an item of shop. The files beside them say what it answers.
type stand struct {
	t     *testing.T
	root  string
	tools Tools
}

const standIn = `#!/bin/sh
s='@S@'
commit() { echo "$1" >> "$s/app/graph/log"; git -C "$s/app" add -f graph/log; git -C "$s/app" commit -q -m "$1"; }
# forma commits an accepted change and its proposal, not the drop; an older one
# does not, as the stand-in with a file "old-forma" beside it.
accept() { [ -f "$s/old-forma" ] && return 0
	set -- graph/LIB-1/text.md graph/PROP-1/node.json graph/PROP-1/change.diff graph/PROP-1/report.json
	git -C "$s/app" add -f "$@"
	git -C "$s/app" commit -q -m "Accept: $(cat "$s/proposal")" -- "$@"; }
# A file named for a moment makes the stand-in do something then, once.
at() { [ -f "$s/$1" ] || return 0; rm "$s/$1"; case $1 in
	kill-*) kill -9 $PPID; exit 1 ;;
	wait-*) : > "$s/waiting"; sleep 1 ;;
	mine-*) echo mine > "$s/app/graph/mine"; git -C "$s/app" add graph/mine; git -C "$s/app" commit -q -m mine -- graph/mine ;;
	edit-*) echo mine > "$s/app/graph/LIB-9/node.json" ;;
	finder-*) for d in . LIB-1 PROP-1; do echo x > "$s/app/graph/$d/.DS_Store"; done ;;
	esac; }
# A node folder in the project folder $1, as forma writes one.
folder() { d="$1/graph/$2"; shift 2; mkdir -p "$d"; for f in node.json "$@"; do echo "$f" > "$d/$f"; done; }
# The record holds the commit of shop now, unless "race" names another.
show() { c=$(cat "$s/race" 2>/dev/null || git -C "$s/shop" rev-parse HEAD); sed "s/COMMIT/$c/g" "$s/$1" > "$s/links.json"; }
case "$1 $2" in
"link list") cat "$s/links.json" ;;
"link add") commit "Link a to b of shop"; at kill-add; show added.json ;;
"link move") at kill-before-move; commit "Move a link record"; at kill-move; at wait-move; show moved.json ;;
"project list") echo '[{"id":"PRJ-app","name":"app","folder":"'$s'/app"},{"id":"PRJ-shop","name":"shop","folder":"'$s'/shop"}]' ;;
"drop --name") echo "$3" > "$s/drop"; cat >/dev/null; folder "$4" DROP-1 text.md ;;
"intake "*) cat "$s/intake.json" ;;
"change read") cat "$s/read.json" ;;
"propose "*) grep -o '"name":"lgs-[0-9a-f]*"' | cut -d'"' -f4 > "$s/proposal"; folder "$7" PROP-1 change.diff report.json; echo '{"id":"P","applies":true}' ;;
"record "*) echo now > "$s/app/graph/LIB-1/text.md"; at finder-record; at edit-record; at kill-record; at wait-record; at mine-before; accept; at kill-accepted; at wait-accepted; at mine-accepted; at kill-shown; show after.json ;;
"query "*) case "$3" in
	status) echo '{"nodes":[{"id":"LIB-2","name":"core.orders","total":1}]}' ;;
	node) echo '{"id":"LIB-1","name":"core.checkout","intent":"checks out"}' ;;
	inbox) echo '{"inbox":[{"id":"D","name":"'$(cat "$s/drop")'"}]}' ;;
	evals) case "$2" in */shop) cat "$s/evals.json" ;; *) echo '{"evals":[]}' ;; esac ;;
	esac ;;
*) echo "no such command: $*" >&2; exit 2 ;;
esac
`

func newStand(t *testing.T) *stand {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, v := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(v, "t")
	}
	for _, v := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(v, "t@example.invalid")
	}
	s := &stand{t: t, root: root, tools: Tools{Forma: filepath.Join(root, "forma"), Home: t.TempDir()}}
	s.write("forma", strings.ReplaceAll(standIn, "@S@", root), 0o755)
	for _, p := range []string{"app", "shop"} {
		s.write(p+"/graph/a", p, 0o644)
		s.write(p+"/graph/log", "", 0o644)
		s.write(p+"/graph/LIB-1/node.json", p, 0o644)
		s.git(p, "init", "-q")
		s.git(p, "add", "graph")
		s.git(p, "commit", "-q", "-m", "start")
	}
	s.write("evals.json", `{"evals":[{"kind":"promise","text":"places an order","subject":"place_order"},{"kind":"budget","text":"time to answer","under":"100 ms","subject":"place_order"}]}`, 0o644)
	s.design("checks out", "old\n")
	s.write("intake.json", `{"graph":"g","nodes":[{"id":"LIB-1","name":"core.checkout","manifest":"{\"intent\":\"checks out\"}","text":"old\n"}]}`, 0o644)
	return s
}

// design is what the stand-in's `change read` answers, in the words of forma.
func (s *stand) design(intent, text string) {
	s.t.Helper()
	manifest := map[string]any{}
	if intent != "" {
		manifest["intent"] = intent
	}
	data, err := json.Marshal(map[string]any{"forma": "change-read", "version": 1, "project": "PRJ-app", "graph": "g",
		"commit": "", "uncommitted": false, "nodes": []any{map[string]any{"id": "LIB-1", "name": "core.checkout",
			"kind": "library", "manifest": manifest, "text": text}}})
	if err != nil {
		s.t.Fatal(err)
	}
	s.write("read.json", string(data), 0o644)
}

func (s *stand) write(name, text string, mode os.FileMode) {
	s.t.Helper()
	p := filepath.Join(s.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stand) git(project string, args ...string) string {
	s.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", filepath.Join(s.root, project)}, args...)...).CombinedOutput()
	if err != nil {
		s.t.Fatal(string(out), err)
	}
	return strings.TrimSpace(string(out))
}

// answers is what link list prints with one link of each given item.
func (s *stand) answers(file, follow, state string, behind int, items ...string) {
	s.t.Helper()
	all := []any{}
	for _, item := range items {
		name, id := item, "EXP-"+item
		all = append(all, map[string]any{"node": "LIB-1", "node_name": "core.checkout", "other_project": "PRJ-shop",
			"other_project_name": "shop", "item": id, "item_names": []string{name}, "follow": follow,
			"checked": map[string]string{"commit": "COMMIT"}, "state": state, "versions_behind": behind})
	}
	data, err := json.Marshal(map[string]any{"project": "PRJ-app", "links": all})
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(file, string(data), 0o644)
}

// broken is a repair of the one broken link, as its workflow would ask it.
func (s *stand) broken() Proposal {
	s.t.Helper()
	s.answers("links.json", "latest", stateBroken, 0, "create_order")
	s.answers("added.json", "latest", stateBroken, 0, "create_order")
	var added map[string]any
	// The new link beside the old one, then the new one alone.
	s.answers("after.json", "latest", "current", 0, "place_order")
	s.answers("new.json", "latest", "current", 0, "place_order")
	data, err := os.ReadFile(filepath.Join(s.root, "new.json"))
	if err != nil || json.Unmarshal(data, &added) != nil {
		s.t.Fatal(err)
	}
	old, err := os.ReadFile(filepath.Join(s.root, "links.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	var both map[string]any
	if err := json.Unmarshal(old, &both); err != nil {
		s.t.Fatal(err)
	}
	both["links"] = append(both["links"].([]any), added["links"].([]any)...)
	data, err = json.Marshal(both)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write("added.json", string(data), 0o644)
	b, err := s.tools.Broken(context.Background(), []string{"PRJ-app"})
	if err != nil || len(b.Cards) != 1 {
		s.t.Fatal(b, err)
	}
	c := b.Cards[0]
	return Proposal{Project: c.Project.ID, Node: c.Node.ID, Other: c.Other, Item: c.Item, Digest: c.Digest, Names: []string{"place_order"}}
}

// behind is the draft for the one pinned link that is behind.
func (s *stand) behind(prose string) Draft {
	s.t.Helper()
	s.answers("links.json", "pinned", stateChanged, 1, "place_order")
	s.answers("moved.json", "pinned", "current", 0, "place_order")
	s.answers("after.json", "pinned", "current", 0, "place_order")
	b, err := s.tools.Behind(context.Background(), "PRJ-app")
	if err != nil || len(b.Links) != 1 {
		s.t.Fatal(b, err)
	}
	x := Draft{Project: b.Project.ID, Digest: b.Digest}
	x.Edits = append(x.Edits, struct {
		Node     string `json:"node"`
		Manifest string `json:"manifest"`
		Text     string `json:"text"`
	}{"LIB-1", "", prose})
	return x
}

// A step Centurion repeats after its daemon died finds its change made.
func TestAnApplyAskedAgainIsAnsweredAsDone(t *testing.T) {
	ctx := context.Background()
	for name, apply := range map[string]func(*stand) func() (Applied, error){
		"repair": func(s *stand) func() (Applied, error) {
			x := s.broken()
			return func() (Applied, error) { return s.tools.Repair(ctx, x) }
		},
		"catch-up": func(s *stand) func() (Applied, error) {
			x := s.behind("new")
			return func() (Applied, error) { return s.tools.CatchUp(ctx, x) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStand(t)
			ask := apply(s)
			start := s.git("app", "rev-parse", "HEAD")
			if got, err := ask(); err != nil || !got.Applied {
				t.Fatal(got, err)
			}
			after := s.git("app", "rev-parse", "HEAD")
			if got, err := ask(); err != nil || !got.Applied || after == start || s.git("app", "rev-parse", "HEAD") != after {
				t.Fatal(got, err)
			}
			// Taken back by hand, it is not done any more.
			s.git("app", "reset", "-q", "--hard", start)
			if got, err := ask(); err != nil || got.Applied {
				t.Fatal(got, err)
			}
		})
	}
}

// What is written is at the commit of the other project that was shown.
func TestTheRecordHoldsTheCommitThatWasShown(t *testing.T) {
	ctx := context.Background()
	for _, what := range []string{"while the question is open", "while it is written"} {
		t.Run(what, func(t *testing.T) {
			s := newStand(t)
			repair := s.broken()
			shown, err := s.tools.CheckRepair(ctx, repair)
			head := s.git("shop", "rev-parse", "HEAD")[:12]
			if err != nil || !strings.Contains(shown.Summary, "at commit "+head) || !strings.Contains(shown.Summary, "time to answer under 100 ms") ||
				!strings.Contains(shown.Summary, "takes, gives or fails") {
				t.Fatal(shown, err)
			}
			start := s.git("app", "rev-parse", "HEAD")
			change := func() {
				if what == "while it is written" {
					s.write("race", strings.Repeat("b", 40), 0o644)
					return
				}
				// The promise and budget read the same.
				s.git("shop", "commit", "-q", "--allow-empty", "-m", "gives")
			}
			change()
			got, err := s.tools.Repair(ctx, repair)
			if err != nil || got.Applied || s.git("app", "rev-parse", "HEAD") != start {
				t.Fatal(got, err)
			}
			os.Remove(filepath.Join(s.root, "race"))
			draft := s.behind("new")
			shown, err = s.tools.CheckCatchUp(ctx, draft)
			head = s.git("shop", "rev-parse", "HEAD")[:12]
			if err != nil || !strings.Contains(shown.Summary, "commit "+head) || !strings.Contains(shown.Summary, "under 100 ms") ||
				!strings.Contains(shown.Summary, "takes, gives or fails") {
				t.Fatal(shown, err)
			}
			change()
			got, err = s.tools.CatchUp(ctx, draft)
			if err != nil || got.Applied || s.git("app", "rev-parse", "HEAD") != start || s.git("app", "status", "--porcelain") != "" {
				t.Fatal(got, err)
			}
		})
	}
}

// Nothing is written that the question did not show whole.
func TestADraftIsShownWholeOrRefused(t *testing.T) {
	s := newStand(t)
	s.design("", strings.Repeat("was ", 1500))
	long := strings.Repeat("word ", 1100) + "THE-TAIL"
	got, err := s.tools.CheckCatchUp(context.Background(), s.behind(long))
	if err != nil || !got.OK || !strings.Contains(got.Summary, long) || !strings.Contains(got.Summary, "old (its start only; it has 6000 bytes)") {
		t.Fatal(got.OK, got.Refused, err)
	}
	got, err = s.tools.CheckCatchUp(context.Background(), s.behind(strings.Repeat("word ", 4000)))
	if err != nil || got.OK || !strings.Contains(got.Refused, "too long to show whole") {
		t.Fatal(got.OK, got.Refused, err)
	}
}
