package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	was := terminal
	t.Cleanup(func() { terminal = was })
	for answer, want := range map[string]bool{"yes\n": true, "Y\n": true, "no\n": false, "\n": false, "": false} {
		terminal = func() io.Reader { return strings.NewReader(answer) }
		var errw bytes.Buffer
		a := &app{stderr: &errw}
		got, err := a.ask("/old", "/new")
		if got != want || (err == nil) != want || !strings.Contains(errw.String(), "Copy it?") {
			t.Errorf("%q: %v %v", answer, got, err)
		}
	}
	terminal = func() io.Reader { return nil }
	var errw bytes.Buffer
	_, err := (&app{stderr: &errw}).ask("/old", "/new")
	if err == nil || !strings.Contains(err.Error(), "--copy-from-centurion") || !strings.Contains(err.Error(), "--fresh") || errw.Len() != 0 {
		t.Fatal(err, errw.String())
	}
}
