package gobotlib_test

import (
	"errors"
	"testing"

	"github.com/np-d/gobotlib"
)

func TestReexports(t *testing.T) {
	err := gobotlib.MarkRetryable(gobotlib.ErrNoFlow)
	if !gobotlib.IsRetryable(err) || !errors.Is(err, gobotlib.ErrNoFlow) {
		t.Fatal("reexport de erros")
	}
	if gobotlib.OutboundID("a", 1) != "a:1" {
		t.Fatal("OutboundID")
	}
	var s gobotlib.Session
	s.State = gobotlib.StateCollecting
	if !s.Active() {
		t.Fatal("Active")
	}
}
