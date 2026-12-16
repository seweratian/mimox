package stockengine

import (
	"errors"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestAdapterSetModeRequiresTheActiveDeployment(t *testing.T) {
	if err := (&Adapter{}).SetMode(t.Context(), "gone", "global"); !errors.Is(err, session.ErrDeploymentChanged) {
		t.Fatalf("SetMode without a deployment = %v, want ErrDeploymentChanged", err)
	}
}
