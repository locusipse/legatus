package run

import (
	"errors"
	"testing"
)

func wantCode(t *testing.T, err error, code int) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %v, want exit %d", err, code)
	}
}
