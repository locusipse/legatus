package folders

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mine = "# mine\n[grant_program.\"make\"]\npath = '/usr/bin/make'\nworkflow = \"legatus/build@1\"\ndigest = \"x\""

func build() Grant {
	return Grant{Kind: GrantProgram, Label: "lgs-2 legatus/build program", Path: "/h/bin/lgs",
		Workflow: "legatus/build@10", Digest: strings.Repeat("a", 64), Children: strings.Repeat("b", 64)}
}

func TestAGrantOfAWorkflowIsATableOfFourKeys(t *testing.T) {
	g := build()
	text, err := SetGrant(mine, g)
	if err != nil {
		t.Fatal(err)
	}
	want := mine + "\n\n" + marker(GrantProgram, g.Label) + "\n[grant_program.\"lgs-2 legatus/build program\"]\npath = \"/h/bin/lgs\"\n" +
		"workflow = \"legatus/build@10\"\ndigest = \"" + g.Digest + "\"\nchildren = \"" + g.Children + "\""
	if text != want {
		t.Fatalf("got %q\nwant %q", text, want)
	}
	if again, err := SetGrant(text, g); err != nil || again != text {
		t.Fatalf("not idempotent: %v %q", err, again)
	}
	if got := Grants(text); len(got) != 1 || got[0] != g {
		t.Fatalf("%+v", got)
	}
	if back, err := RemoveGrant(text, g.Kind, g.Label); err != nil || back != mine {
		t.Fatalf("%v %q", err, back)
	}
	// Another form of the workflow takes the table's place.
	g.Digest, g.Children = strings.Repeat("c", 64), ""
	changed, err := SetGrant(text, g)
	if err != nil {
		t.Fatal(err)
	}
	if got := Grants(changed); len(got) != 1 || got[0] != g || strings.Contains(changed, "children") {
		t.Fatalf("%+v\n%s", got, changed)
	}
}

// The tables an earlier lgs wrote hold a path alone, and are lgs's too.
func TestTheGrantsOfAnEarlierLgsAreRead(t *testing.T) {
	text, err := Set(mine, GrantFolder, "lgs-work", "/h/work")
	if err != nil {
		t.Fatal(err)
	}
	got := Grants(text)
	if len(got) != 1 || got[0] != (Grant{Kind: GrantFolder, Label: "lgs-work", Path: "/h/work"}) {
		t.Fatalf("%+v", got)
	}
	if back, err := RemoveGrant(text, GrantFolder, "lgs-work"); err != nil || back != mine {
		t.Fatalf("%v %q", err, back)
	}
}

func TestAGrantWithAKeyOfAPersonsIsLeft(t *testing.T) {
	text, err := SetGrant("", build())
	if err != nil {
		t.Fatal(err)
	}
	text += "until = \"today\"\n"
	if back, err := RemoveGrant(text, GrantProgram, build().Label); err == nil || back != text {
		t.Fatalf("%v %q", err, back)
	}
	if _, err := SetGrant(text, build()); err == nil {
		t.Fatal("written over")
	}
}

// The files in testdata are what `centurion workflow digest <folder> --json`
// printed, unchanged: of this repository's workflows, and of a folder whose one
// workflow starts a child that is not in it.
func TestDigestsOfWorkflows(t *testing.T) {
	read := func(name string) map[string]Digest {
		answer, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		d, err := Digests(answer)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := read("workflow-digests.json")
	got := d["legatus/build"]
	if got.At() != "legatus/build@10" || len(got.Digest) != 64 || len(got.Children) != 64 || got.Digest == got.Children || len(got.Missing) != 0 {
		t.Fatalf("%+v", got)
	}
	if got := d["legatus/assess-draft"]; len(got.Digest) != 64 || got.Children != "" {
		t.Fatalf("%+v", got)
	}
	got = read("workflow-digests-missing.json")["legatus/assess"]
	if len(got.Digest) != 64 || got.Children != "" || len(got.Missing) != 1 {
		t.Fatalf("%+v", got)
	}
}

// An answer that does not give every digest is read as none: an entry written
// from it would hold for nothing.
func TestAnAnswerWithoutDigestsIsRefused(t *testing.T) {
	hex := strings.Repeat("a", 64)
	one := func(fields string) string {
		return `{"format":"centurion.workflow-digests.v1","workflows":[{"name":"a/b","version":1,` + fields + `}]}`
	}
	if _, err := Digests([]byte(one(`"content_sha256":"` + hex + `","children_sha256":"","missing":[]`))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", `{"format":"other","workflows":[]}`, "Usage: centurion workflow ",
		one(`"digest":"` + hex + `","children":"","missing":[]`),
		one(`"content_sha256":"","children_sha256":"","missing":[]`),
		one(`"content_sha256":"aa","children_sha256":"","missing":[]`),
		one(`"content_sha256":"` + strings.Repeat("g", 64) + `","children_sha256":"","missing":[]`),
		one(`"content_sha256":"` + hex + `","missing":[]`),
		one(`"content_sha256":"` + hex + `","children_sha256":"bb","missing":[]`),
		one(`"content_sha256":"` + hex + `","children_sha256":""`),
	} {
		if _, err := Digests([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}
