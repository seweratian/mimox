//go:build mimox_openwrt

package stockengine

import (
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestRemoteRulesBeforePublish(t *testing.T) {
	loaded := []session.RuleProvider{
		{VehicleType: "inline"}, {VehicleType: "file"},
		{VehicleType: "http", UpdatedAt: time.Unix(10, 0)},
		{VehicleType: "http", RuleCount: 1},
	}
	if err := verifyRuleResources(loaded); err != nil {
		t.Fatal(err)
	}
	err := verifyRuleResources(append(loaded, session.RuleProvider{Name: "missing", VehicleType: "http"}))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatal(err)
	}
}
