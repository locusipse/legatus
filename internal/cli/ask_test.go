//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/locusipse/legatus/internal/faketerm"
)

// askEnv makes the test binary ask one question, after a while.
const askEnv = "LGS_TEST_ASK"

func askLater() {
	fmt.Println("started")
	time.Sleep(3 * time.Second)
	fmt.Println("answer:", (&app{stderr: os.Stderr}).yes(context.Background(), "keep them?"))
}

// Only a y or yes typed in answer to the question is a yes.
func TestOnlyWhatIsTypedInAnswerIsAYes(t *testing.T) {
	for _, c := range []struct {
		before, answer string
		yes            bool
	}{
		{"y\r", "\r", false},
		{"y", "\r", false},
		{"", "y x\r", false},
		{"", "y\r", true},
		{"n\r", " YES \r", true},
	} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), askEnv+"=1")
		term := faketerm.Start(t, cmd)
		term.Wait("started")
		if c.before != "" {
			term.Send(c.before)
		}
		term.Wait("[y/N]")
		term.Send(c.answer)
		term.Exit()
		if got := strings.Contains(term.Text(), "answer: true"); got != c.yes {
			t.Errorf("before %q, answered %q: %v\n%s", c.before, c.answer, got, term.Text())
		}
	}
}
