package release

import (
	"strings"
	"testing"
)

const sum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParse(t *testing.T) {
	asset := "asset centurion 0.2.0 darwin-arm64 locusipse/centurion v0.2.0 centurion-0.2.0-darwin-arm64.tar.gz " + sum
	for _, tc := range []struct {
		name, in, err string
	}{
		{"valid", "# c\n\nformat 1\nrelease 2026.12.0\n" + asset + "\n", ""},
		{"empty", "", "is not format 1"},
		{"other format", "format 2\nrelease 1\n", "is not format 1"},
		{"no release", "format 1\n" + asset + "\n", "no valid release name"},
		{"unsafe file", "format 1\nrelease 1\nasset c 1 p o/r v1 ../x.tar.gz " + sum + "\n", "unsafe asset line"},
		{"bad repo", "format 1\nrelease 1\nasset c 1 p o/r/x v1 x.tar.gz " + sum + "\n", "bad repository"},
		{"bad sum", "format 1\nrelease 1\nasset c 1 p o/r v1 x.tar.gz ABC\n", "bad sha256"},
		{"short line", "format 1\nrelease 1\nasset c 1 p o/r v1 x.tar.gz\n", "want 7 fields"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse(strings.NewReader(tc.in))
			if tc.err == "" {
				if err != nil {
					t.Fatal(err)
				}
				if m.Release != "2026.12.0" || len(m.Assets) != 1 || m.Assets[0].Repo != "locusipse/centurion" {
					t.Fatalf("parsed %+v", m)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want an error with %q", err, tc.err)
			}
		})
	}
}

func TestFor(t *testing.T) {
	all := func(platform string) []Asset {
		var out []Asset
		for _, c := range Components {
			out = append(out, Asset{Component: c, Platform: platform})
		}
		return out
	}
	for _, tc := range []struct {
		name string
		m    Manifest
		p    string
		err  string
	}{
		{"no such platform", Manifest{FormaExplorer: "1", Assets: all("p1")}, "p3", "has nothing for p3"},
		{"listed twice", Manifest{FormaExplorer: "1", Assets: append(all("p1"), all("p1")...)}, "p1", "twice"},
		{"a component is missing", Manifest{FormaExplorer: "1", Assets: all("p1")[1:]}, "p1", "has no forma"},
		{"no viewer version", Manifest{Assets: all("p1")}, "p1", "Forma Explorer"},
		{"complete", Manifest{FormaExplorer: "1", Assets: append(all("p1"), all("p2")...)}, "p2", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.m.For(tc.p)
			if tc.err == "" {
				if err != nil || len(got) != len(Components) {
					t.Fatalf("%v %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("got %v, want %q", err, tc.err)
			}
		})
	}
}

func TestParseSums(t *testing.T) {
	sums, err := ParseSums(strings.NewReader(sum + "  a\n" + sum + " *b\n"))
	if err != nil || sums["a"] != sum || sums["b"] != sum {
		t.Fatalf("%v %v", sums, err)
	}
	for _, bad := range []string{"xyz  a\n", sum + "  a\n" + sum + "  a\n", sum + "\n"} {
		if _, err := ParseSums(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
