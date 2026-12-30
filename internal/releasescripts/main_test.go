package releasescripts_test

import (
	"os"
	"testing"

	"github.com/locusipse/legatus/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.Clear()
	os.Exit(m.Run())
}
