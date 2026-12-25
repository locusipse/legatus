package home

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDir(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	installed := t.TempDir()
	if err := os.WriteFile(filepath.Join(installed, "manifest.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(installed, "bin", "lgts")
	for _, tc := range []struct {
		name, env, self, want string
		fails                 bool
	}{
		{name: "default", self: "/x/lgts", want: filepath.Join(user, ".legatus")},
		{name: "the install it runs from", self: self, want: installed},
		{name: "the setting wins", env: "/set/here/", self: self, want: "/set/here"},
		{name: "relative", env: "rel", self: self, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(Env, tc.env)
			got, err := Dir(tc.self)
			if (err != nil) != tc.fails || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestToolOf(t *testing.T) {
	for component, want := range map[string]string{
		"forma": "FORMA_HOME", "planar": "PLANAR_HOME", "centurion": "CENTURION_HOME",
		"centurion-explorer": "CENTURION_HOME", "planar-explorer": "PLANAR_HOME", "other": "",
	} {
		if tool, _ := ToolOf(component); tool.Setting != want {
			t.Errorf("%s: %q, want %q", component, tool.Setting, want)
		}
	}
}
