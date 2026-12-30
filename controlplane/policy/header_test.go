package policy

import (
	"encoding/json"
	"github.com/seweratian/mimox/controlplane/catalog"
	"testing"
)

func TestHTTPHeadersSurviveImportAndEdit(t *testing.T) {
	for _, network := range []string{"http", "ws"} {
		t.Run(network, func(t *testing.T) {
			spec := auditBase("vmess")
			spec["uuid"], spec["network"], spec["cipher"] = auditUUID, network, "auto"
			if network == "http" {
				spec["http-opts"] = catalog.Config{"method": "POST", "path": []any{"/demo"}, "headers": catalog.Config{"Host": []any{"edge.invalid"}, "User-Agent": []any{"example"}}}
			} else {
				spec["ws-opts"] = catalog.Config{"path": "/demo", "headers": catalog.Config{"Host": "edge.invalid", "User-Agent": "example"}}
			}
			out, reason := XrayFor(spec)
			if out == nil {
				t.Fatal(reason)
			}
			raw, err := json.Marshal(catalog.Config{"outbounds": []any{out}})
			if err != nil {
				t.Fatal(err)
			}
			nodes, warnings, err := catalog.ParseNodeImport(string(raw), rebuildOutbound)
			if err != nil || len(nodes) != 1 || nodes[0].Spec == nil {
				t.Fatalf("dual engine import failed %v %v", err, warnings)
			}
			edited, engine, err := ResyncNode(NodeEdit{MihomoSpec: nodes[0].Spec, StoredXray: out, PatchChanged: true, NewPatch: catalog.Config{"port": int64(8443)}, Engine: "xray", EngineSet: true})
			if err != nil || engine != "xray" {
				t.Fatalf("engine %s: %v", engine, err)
			}
			stream := mapValue(XrayEngineForm(edited)["streamSettings"])
			if network == "http" {
				request := mapValue(mapValue(mapValue(stream["tcpSettings"])["header"])["request"])
				if request["method"] != "POST" || !sameJSONValue(request["headers"], mapValue(spec["http-opts"])["headers"]) {
					t.Fatal(request)
				}
			} else if mapValue(mapValue(stream["wsSettings"])["headers"])["User-Agent"] != "example" {
				t.Fatal(stream)
			}
		})
	}
}
