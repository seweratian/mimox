package session

import (
	"errors"
	"fmt"
	"testing"
)

func TestFaultsKeepTheReason(t *testing.T) {
	cause := errors.New("bind")
	occupied := Because(ReasonPortInUse, fmt.Errorf("listener: %w", cause))
	if !errors.Is(occupied, cause) {
		t.Fatal("the cause is lost")
	}
	for want, err := range map[string]error{
		"":              cause,
		ReasonPortInUse: fmt.Errorf("start: %w", errors.Join(occupied, errors.New("stop"))),
		"proxy[2]":      errors.Join(&EngineCheckError{Engine: "mihomo", Category: "proxy[2]"}, occupied),
	} {
		if f := makeFault("DeployFailed", "activate", err); f.Reason != want {
			t.Errorf("%v: reason %q, want %q", err, f.Reason, want)
		}
	}
	if got := (Fault{Code: "DeployFailed", Message: "bind", Reason: ReasonPortInUse}).Error(); got != "DeployFailed (port-in-use): bind" {
		t.Error(got)
	}
}
