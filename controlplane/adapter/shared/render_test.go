package shared

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestUnmarkedGatewayLeavesXrayUnmarked(t *testing.T) {
	var plugin any = catalog.Config{"outbounds": []any{catalog.Config{"protocol": "freedom"}}}
	if err := markXrayOutbounds(plugin, &Gateway{RedirPort: 7892}); err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(plugin); strings.Contains(string(data), "mark") {
		t.Fatalf("unmarked gateway marked Xray: %s", data)
	}
}
