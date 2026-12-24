package shared

import (
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

func TestCheckedConfigurationLeavesOutOnlyTheFakeIPTable(t *testing.T) {
	r, err := Render(t.Context(), session.Candidate{
		PlanID: "p", ProfileID: 1,
		Plan:     catalog.Config{"mixed-port": 0, "proxies": []any{}, "rules": []any{"MATCH,DIRECT"}, "profile": catalog.Config{"tracing": true}},
		Bindings: catalog.Config{"managed.mixed-port": 0},
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	decode := func(raw []byte) (catalog.Config, catalog.Config) {
		var config catalog.Config
		if err := yaml.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		profile, _ := config["profile"].(catalog.Config)
		return config, profile
	}
	run, runProfile := decode(r.Mihomo)
	check, checkProfile := decode(r.MihomoCheck)
	if runProfile["store-fake-ip"] != true || checkProfile["store-fake-ip"] != false || runProfile["tracing"] != true {
		t.Fatalf("profile sections %v and %v", runProfile, checkProfile)
	}
	checkProfile["store-fake-ip"] = true
	if !reflect.DeepEqual(run, check) {
		t.Errorf("the check differs elsewhere:\n%v\n%v", run, check)
	}
}
