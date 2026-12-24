package zero

import (
	"encoding/json"
	"testing"
)

func TestControlHealthDecodesCore149InboundListenersAndDegradedStates(t *testing.T) {
	raw := `{
		"core_instance_id": "core-149",
		"engine_build_id": "0.0.3-dev.202612231338",
		"healthy": false,
		"process_alive": true,
		"forwarding_ready": true,
		"degraded_reasons": ["inbound_listener_isolated"],
		"isolated_components": 0,
		"isolated_inbounds": 1,
		"missing_inbounds": 1,
		"pending_cleanup": true,
		"inbound_listeners": [
			{
				"tag": "entry-11",
				"protocol": "direct",
				"transport": "tcp+udp",
				"listen_address": "0.0.0.0",
				"listen_port": 24001,
				"state": "isolated",
				"ready": false,
				"isolated": true,
				"missing": true,
				"last_failure": {
					"operation": "accept",
					"stage": "accept",
					"reason": "io_error",
					"impact": "component",
					"io_kind": "other",
					"os_error": 24,
					"summary": "accept failed"
				},
				"recovery": {
					"phase": "rebuilding",
					"attempts": 2,
					"max_attempts": 8
				}
			},
			{
				"tag": "entry-12",
				"protocol": "direct",
				"transport": "tcp",
				"listen_address": "0.0.0.0",
				"listen_port": 24002,
				"state": "ready",
				"ready": true,
				"capacity_waiting": true,
				"capacity_wait_count": 3
			}
		]
	}`

	var health ControlHealth
	if err := json.Unmarshal([]byte(raw), &health); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}
	if health.IsHealthy() {
		t.Fatalf("expected degraded health with isolated inbound to report IsHealthy=false")
	}
	if !health.HasInboundListenerDetails() {
		t.Fatalf("expected HasInboundListenerDetails=true")
	}
	if health.HasLegacyIsolationWithoutDetails() {
		t.Fatalf("expected HasLegacyIsolationWithoutDetails=false when inbound_listeners present")
	}
	if !health.HasCapacityPressure() {
		t.Fatalf("expected HasCapacityPressure=true")
	}
	if health.IsolatedInbounds != 1 || health.MissingInbounds != 1 || len(health.DegradedReasons) != 1 {
		t.Fatalf("unexpected degraded counters: %+v", health)
	}
	if len(health.InboundListeners) != 2 || health.InboundListeners[0].IsListeningReady() || !health.InboundListeners[1].IsListeningReady() {
		t.Fatalf("unexpected inbound listener readiness: %+v", health.InboundListeners)
	}

	cloned := health.Clone()
	cloned.DegradedReasons[0] = "mutated"
	cloned.InboundListeners[0].Tag = "mutated"
	if health.DegradedReasons[0] != "inbound_listener_isolated" || health.InboundListeners[0].Tag != "entry-11" {
		t.Fatalf("Clone did not deep copy slices: %+v", health)
	}

	legacy := ControlHealth{
		CoreInstanceID:   "core-old",
		IsolatedInbounds: 1,
	}
	if legacy.IsHealthy() || !legacy.HasLegacyIsolationWithoutDetails() {
		t.Fatalf("legacy kernel with isolated_inbounds=1 and no inbound_listeners must be flagged: %+v", legacy)
	}

	// An inbound_listeners entry with neither ready nor state MUST NOT default to ready.
	tagOnly := ControlInboundListenerHealth{Tag: "entry-801"}
	if tagOnly.IsListeningReady() {
		t.Fatalf("listener without explicit ready or state must not be treated as ready")
	}
	portTransportOnly := ControlInboundListenerHealth{Tag: "entry-801", ListenPort: 25001, Transport: "tcp+udp"}
	if portTransportOnly.IsListeningReady() {
		t.Fatalf("listener with port/transport only and no ready/state must not be treated as ready")
	}
}
