package folders

import (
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

func TestDigestsOfWorkflows(t *testing.T) {
	d, err := Digests([]byte(`{"format":"centurion.workflow-digests.v1","workflows":[
	  {"name":"legatus/build","version":10,"digest":"aa","children":"bb"},
	  {"name":"legatus/assess","version":4,"digest":"cc","missing":["legatus/assess-draft@2"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := d["legatus/build"]; got.At() != "legatus/build@10" || got.Digest != "aa" || got.Children != "bb" || len(got.Missing) != 0 {
		t.Fatalf("%+v", got)
	}
	if len(d["legatus/assess"].Missing) != 1 {
		t.Fatalf("%+v", d)
	}
	for _, bad := range []string{"", `{"format":"other","workflows":[]}`, "Usage: centurion workflow "} {
		if _, err := Digests([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}
