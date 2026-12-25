package zero

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

// Point ZERO_FLOW_FIXTURE at crates/api/tests/fixtures/flow_observations.json
// in the kernel checkout. Never substitute zeroes for absent wire fields.
func TestNativeFlowFixture(t *testing.T) {
	path := os.Getenv("ZERO_FLOW_FIXTURE")
	if path == "" {
		t.Skip("set ZERO_FLOW_FIXTURE")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]json.RawMessage
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	client := func(name string) *ControlClient {
		t.Helper()
		if cases[name] == nil {
			t.Fatal("missing fixture", name)
		}
		return NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{"api_id": "zero.api.v2", "id": req["id"], "ok": true, "result": cases[name]})
		})
	}
	rows, err := client("active_flows_limit_1").ActiveFlowsContext(t.Context(), 1, nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	rate := rows[0].Throughput
	if rows[0].Auth == nil || rows[0].Auth.PrincipalKey != "subject-a" || rate == nil || rate.Upload == nil || *rate.Upload != 1200 || rate.Download == nil || *rate.Download != 2400 || rate.SampledAt == nil || *rate.SampledAt != 13500 {
		t.Fatal("lost identity, timestamp or B/s direction")
	}
	counts, err := client("counts").PrincipalCounts(t.Context(), "instance-a")
	if err != nil || counts["subject-a"] != 2 {
		t.Fatal("incomplete registry", err)
	}
	counts, err = client("after_close").PrincipalCounts(t.Context(), "instance-a")
	if err != nil || counts == nil || len(counts) != 0 {
		t.Fatal("expected observed empty registry", err)
	}
	rows, err = client("legacy_without_rates").ActiveFlowsContext(t.Context(), 1, nil)
	if err != nil || len(rows) != 1 || rows[0].FlowID != "1" || rows[0].Throughput != nil || rows[0].Traffic == nil || rows[0].Traffic.BytesUp != 4001 || rows[0].Traffic.BytesDown != 6500 {
		t.Fatal("legacy totals must survive absent rates", err)
	}
}
