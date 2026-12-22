package zero

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func TestNativeControlWireFields(t *testing.T) {
	client := NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
		result := map[string]any{}
		switch req["type"] {
		case "command":
			var p map[string]any
			data, err := json.Marshal(req["params"])
			if err != nil || json.Unmarshal(data, &p) != nil {
				t.Fatal(err)
			}
			if p["target"] != "qa.invalid" || p["protocol"] != "udp" || p["inbound_tag"] != "lan" || p["network"] != nil || p["host"] != nil {
				t.Fatalf("wrong route request %s", data)
			}
			result["result"] = map[string]any{"route_action": map[string]string{"route": "edge"}, "matched_rule": map[string]int{"index": 0}}
		case "query":
			for name, raw := range req["request"].(map[string]any) {
				if raw.(map[string]any)["filter"] == nil {
					t.Errorf("%s has no filter", name)
				}
				record := json.RawMessage(`{"flow_id":"x","inbound":{"tag":"lan"},"path":{"outbound":{"tag":"edge"}},"target":{"host":"qa.invalid","port":53,"resolved_ip":"192.0.2.1"},"route":{"action":"route"},"timing":{"started_at_unix_ms":1,"last_activity_at_unix_ms":2,"ended_at_unix_ms":3}}`)
				result[name] = []any{map[string]any{"record": record}, record}
			}
		}
		return json.Marshal(map[string]any{"id": req["id"], "api_id": "zero.api.v2", "ok": true, "result": result})
	})
	trace, err := client.TraceRouteContext(t.Context(), TraceRouteParams{Domain: "qa.invalid", Network: "udp", Inbound: "lan"})
	if err != nil || trace.Action != "route" || trace.Outbound != "edge" || trace.MatchedRuleIndex == nil || *trace.MatchedRuleIndex != 0 {
		t.Fatalf("route=%+v err=%v", trace, err)
	}
	for _, query := range []string{"active_flows", "recent_flows"} {
		records, err := client.queryFlowsContext(t.Context(), query, 12, nil)
		if err != nil || len(records) != 2 {
			t.Fatalf("%s %v %v", query, records, err)
		}
		for _, r := range records {
			if r.InboundTag != "lan" || r.OutboundTag != "edge" || r.RuleAction != "route" || r.Destination == nil || r.Destination.Host != "qa.invalid" || r.Destination.Port != 53 || r.Destination.IP != "192.0.2.1" || r.UpdatedAtUnixMS == nil || *r.UpdatedAtUnixMS != 2 || r.ClosedAtUnixMS == nil || *r.ClosedAtUnixMS != 3 {
				t.Fatalf("lost fields %+v", r)
			}
		}
	}
}

func TestNodeRouteWireRejectsInvalidReferences(t *testing.T) {
	for _, cfg := range []string{
		`{"route_policy":{"rules":[{"condition":{"type":"not","condition":{"type":"rule_set","tag":"missing"}},"action":{"type":"direct"}}]}}`,
		`{"control_link":{"auto_subscribe_events":["flow.started","flow.started"]}}`,
		`{"control_link":{"auto_subscribe_events":["unknown.event"]}}`,
		`{"route_policy":{"dns_dispatch":[{"server":"corp","condition":{"type":"domain","values":["qa.invalid"]}}]}}`,
		`{"route_policy":{"dns_servers":{"local":{"type":"system"}},"dns_default_server":"missing"}}`,
		`{"route_policy":{"dns_servers":{"local":{"type":"system"}},"dns_default_server":"local","dns_dispatch":[{"server":"corp","condition":{"type":"domain","values":["qa.invalid"]}}]}}`,
		`{"route_policy":{"dns_servers":{"local":{"type":"udp","host":"bad"}},"dns_default_server":"local"}}`,
	} {
		if _, err := ParseAndValidateNodeZeroConfig(cfg); err == nil {
			t.Errorf("accepted %s", cfg)
		}
		if _, err := ReadNodeZeroConfig(cfg); err != nil {
			t.Errorf("cannot recover draft: %v", err)
		}
	}
}

func TestNodeRouteWireAgainstKernel(t *testing.T) {
	cfg := `{"route_policy":{
 "rules":[{"condition":{"type":"all","conditions":[
 {"type":"ip_version","value":4},{"type":"ip_cidr","values":[" 192.0.2.0/24 "]},
 {"type":"any","conditions":[{"type":"source_ip_cidr","values":["10.0.0.0/8"]},{"type":"not","condition":{"type":"app_protocol","values":["tls"]}}]}]},"action":{"type":"reject"}}],
 "dns_servers":{"local":{"type":"system"},"corp":{"type":"udp","host":"192.0.2.53"}},
 "dns_default_server":"local","dns_dispatch":[{"condition":{"type":"domain_exact","values":["qa.invalid"]},"server":"corp"}]}}`
	raw, _, err := (RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}).Render(RuntimeConfigurationRenderRequest{Now: time.Now(), NodeID: 1, APIKey: "fixture", ControlLink: true, Snapshot: network.RuntimeConfigurationSnapshot{SiteURL: "https://panel.invalid", NodeConfig: cfg}})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route struct{ Rules []NodeRouteRule }
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Route.Rules) != 1 {
		t.Fatal(err)
	}
	want := `{"items":[{"type":"ip_version","values":[4]},{"type":"ip","values":["192.0.2.0/24"]},{"items":[{"type":"source_ip","values":["10.0.0.0/8"]},{"item":{"type":"protocol","values":["tls"]},"type":"not"}],"type":"or"}],"type":"and"}`
	got, _ := json.Marshal(doc.Route.Rules[0].Condition)
	if string(got) != want {
		t.Fatalf("rendered %s", got)
	}
	t.Run("native_validate", func(t *testing.T) {
		binary := os.Getenv("ZERO_NATIVE_TEST_BINARY")
		if binary == "" {
			t.Skip("explicit verified native binary required")
		}
		file := filepath.Join(t.TempDir(), "candidate.json")
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(t.Context(), binary, "validate", file).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	})
}

func TestNodeRouteWireChecksFinalSnapshotTags(t *testing.T) {
	for _, rule := range []string{
		`{"condition":{"type":"not","condition":{"type":"inbound","values":["missing"]}},"action":{"type":"reject"}}`,
		`{"condition":{"type":"inbound","values":["zboard-control-bootstrap"]},"action":{"type":"route","outbound":"missing"}}`,
	} {
		cfg := `{"route_policy":{"rules":[` + rule + `]}}`
		raw, _, err := (RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}).Render(RuntimeConfigurationRenderRequest{Now: time.Now(), NodeID: 1, APIKey: "fixture", ControlLink: true, Snapshot: network.RuntimeConfigurationSnapshot{SiteURL: "https://panel.invalid", NodeConfig: cfg}})
		if err == nil || !strings.Contains(err.Error(), "missing") || len(raw) > 0 {
			t.Errorf("unresolved tag: %s, %v", rule, err)
		}
	}
	policy := &NodeRoutePolicy{Rules: []NodeRouteRule{{Condition: map[string]any{"type": "inbound", "values": []any{"lan"}}, Action: map[string]any{"type": "route", "outbound": "edge"}}}}
	if err := validatePolicyReferences(policy, []map[string]any{{"tag": "lan"}}, map[string]any{"outbound_groups": []any{map[string]any{"tag": "edge"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestFlowRecordUnmarshalPreservesAuthAttributesAndSniffedHost(t *testing.T) {
	raw := `{"flow_id":"f-wire-1","inbound":{"tag":"endpoint-7"},"target":{"host":"198.51.100.5","port":443,"sniffed_host":"api.example.com"},"route":{"action":"route","target":"jp-exit"},"auth":{"scheme":"vless","principal_key":"sp1:7:abc","attributes":{"user":"alice-proto","principal":"sub-7"}}}`
	var rec FlowRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.InboundTag != "endpoint-7" || rec.OutboundTag != "jp-exit" || rec.RuleAction != "route" {
		t.Fatalf("unexpected tags/route: %+v", rec)
	}
	if rec.Destination == nil || rec.Destination.Domain != "api.example.com" || rec.Destination.Port != 443 {
		t.Fatalf("unexpected destination: %+v", rec.Destination)
	}
	if rec.Auth == nil || rec.Auth.Scheme != "vless" || rec.Auth.PrincipalKey != "sp1:7:abc" || rec.Auth.User != "alice-proto" || rec.Auth.Principal != "sub-7" {
		t.Fatalf("unexpected auth: %+v", rec.Auth)
	}
}
