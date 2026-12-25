package zero

import (
	"context"
	"encoding/json"
	"testing"
)

func TestFlowObservationOptionalRates(t *testing.T) {
	// zerodenet/core #152 flow_observations.json, nested record vs legacy.
	var record FlowRecord
	for index, raw := range []string{
		`{"flow_id":"1","throughput":{"upload_bps":1200,"download_bps":2400,"sampled_at_unix_ms":13500},"timing":{"started_at_unix_ms":10000}}`,
		`{"flow_id":"1","throughput":{"upload_bps":0,"sampled_at_unix_ms":13500}}`,
		`{"flow_id":"1"}`,
	} {
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatal(err)
		}
		switch index {
		case 0:
			if record.Throughput == nil || *record.Throughput.Upload != 1200 || *record.Throughput.Download != 2400 || *record.Throughput.SampledAt != 13500 {
				t.Fatal("lost rate direction or observation time")
			}
		case 1:
			if record.Throughput == nil || record.Throughput.Upload == nil || *record.Throughput.Upload != 0 || record.Throughput.Download != nil {
				t.Fatal("missing and zero must differ")
			}
		case 2:
			if record.Throughput != nil {
				t.Fatal("legacy record retained stale rates")
			}
		}
	}
}

func TestPrincipalCountsRequiresCompleteInstanceSnapshot(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"core_instance_id":"a","session_registry_revision":2,"principals":[]}`, true},
		{`{"core_instance_id":"b","session_registry_revision":2,"principals":[]}`, false},
		{`{"core_instance_id":"a","session_registry_revision":2}`, false},
		{`{"core_instance_id":"a","principals":[]}`, false},
		{`{"core_instance_id":"a","session_registry_revision":2,"principals":[{"principal_key":"x"}]}`, false},
		{`{"core_instance_id":"a","session_registry_revision":2,"principals":[{"principal_key":"x","active_flows":1,"last_transition_revision":3}]}`, false},
		{`{"core_instance_id":"a","session_registry_revision":2,"principals":[{"principal_key":"x","active_flows":1},{"principal_key":"x","active_flows":2}]}`, false},
	} {
		c := NewFrameControlClient(func(_ context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{"id": req["id"], "api_id": "zero.api.v2", "ok": true, "result": map[string]any{"principal_flows": json.RawMessage(tc.body)}})
		})
		counts, err := c.PrincipalCounts(t.Context(), "a")
		if (err == nil) != tc.valid || (counts != nil) != tc.valid {
			t.Errorf("unexpected registry result for %s: %v", tc.body, err)
		}
	}
}

func TestFlatFlowSnapshotPreservesOptionalFields(t *testing.T) {
	var entry ControlFlowEntry
	for _, tc := range []struct{ raw, id string }{
		{`{"id":21,"throughput_up_bps":0,"bytes_up":12,"last_activity_at_unix_ms":51}`, "21"},
		{`{"id":0,"bytes_up":12,"bytes_down":2}`, ""},
		{`{"bytes_up":12,"bytes_down":2}`, ""},
		{`{"id":42,"record":{"flow_id":"canonical"}}`, "canonical"},
	} {
		if err := json.Unmarshal([]byte(tc.raw), &entry); err != nil {
			t.Fatal(err)
		}
		r := entry.Normalize()
		if tc.id == "" {
			if r != nil {
				t.Fatal("inferred flow ID")
			}
			continue
		}
		if r == nil || r.FlowID != tc.id {
			t.Fatal("wrong ID")
		}
		if tc.id == "21" && (r.Throughput == nil || r.Throughput.Upload == nil || *r.Throughput.Upload != 0 || r.Throughput.Download != nil || r.Throughput.SampledAt != nil || r.Traffic != nil || r.UpdatedAtUnixMS == nil || *r.UpdatedAtUnixMS != 51) {
			t.Fatal("absent values or sample time inferred")
		}
	}
}
