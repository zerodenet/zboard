package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestZeroPullControlPlaneFullLifecycleAndZeroSSHDiagnostics(t *testing.T) {
	f := newOrderFixture(t)
	endpoint := attachOrderPublishEndpoint(t, f)
	if err := f.h.db.Model(&model.Installation{}).Where("id = ?", 1).Update("site_url", "https://panel.example.test").Error; err != nil {
		t.Fatal(err)
	}
	// Strip SSH completely to prove full zero-SSH Pull operation & diagnostics.
	if err := f.h.db.Model(&model.Node{}).Where("id = ?", endpoint.NodeID).Updates(map[string]any{
		"ssh_host": "", "ssh_user": "", "ssh_pwd": "", "ssh_verified_at": nil,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := f.h.db.Model(&model.User{}).Where("id = ?", 1).Update("is_admin", true).Error; err != nil {
		t.Fatal(err)
	}
	// 1. Admin fetches pull bootstrap (auto-provisions ConnectorKey with zero SSH).
	w := httptest.NewRecorder()
	f.h.NodePullBootstrapHandler(w, announcementRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/nodes/%d/pull-bootstrap", endpoint.NodeID), f.token, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("pull-bootstrap failed: %d %s", w.Code, w.Body.String())
	}
	var bootEnv struct {
		Data nodePullBootstrapResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &bootEnv); err != nil || bootEnv.Data.ConnectorKey == "" || bootEnv.Data.SourceID != fmt.Sprintf("node-%d", endpoint.NodeID) {
		t.Fatalf("unexpected bootstrap payload: %+v err=%v", bootEnv.Data, err)
	}
	if bootEnv.Data.ControlPullSupported || bootEnv.Data.CompatibilityNote == "" {
		t.Fatalf("expected unsupported compatibility hint before native pull checkin: %+v", bootEnv.Data)
	}
	apiKey := bootEnv.Data.ConnectorKey

	if err := enqueueNodeConfigPublish(f.h.db, endpoint.NodeID, endpoint.ID, 1); err != nil {
		t.Fatal(err)
	}

	// 2. Agent polls /api/zero/control/desired -> receives compiled config & deployment_id.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/control/desired?source_id=node-%d&kernel_version=0.2.0&binary_sha256=%s&device_load=1", endpoint.NodeID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	w = httptest.NewRecorder()
	f.h.ZeroControlDesiredHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("desired failed: %d %s", w.Code, w.Body.String())
	}
	var desiredEnv struct {
		Data zeroControlDesiredResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &desiredEnv); err != nil || desiredEnv.Data.UpToDate || desiredEnv.Data.DeploymentID == 0 || desiredEnv.Data.DesiredConfigSHA256 == "" || len(desiredEnv.Data.RuntimeConfig) == 0 {
		t.Fatalf("unexpected desired payload: %+v err=%v", desiredEnv.Data, err)
	}

	// 3. Agent posts /api/zero/control/ack -> commits atomic delivery proof & clears queue.
	ackBody, _ := json.Marshal(zeroControlAckRequest{
		SchemaID:            zeroControlSchemaV1,
		SourceID:            fmt.Sprintf("node-%d", endpoint.NodeID),
		DeploymentID:        desiredEnv.Data.DeploymentID,
		AppliedConfigSHA256: desiredEnv.Data.DesiredConfigSHA256,
		CoreInstanceID:      "core-pull-1",
		ConfigRevision:      1,
		Status:              "applied",
		ConnectionsDrained:  true,
		ClosedFlows:         0,
		KernelVersion:       "0.2.0",
		BinarySHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	ackReq := httptest.NewRequest(http.MethodPost, "/api/zero/control/ack", bytes.NewReader(ackBody))
	ackReq.Header.Set("Authorization", "Bearer "+apiKey)
	ackReq.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	f.h.ZeroControlAckHandler(w, ackReq)
	if w.Code != http.StatusOK {
		t.Fatalf("ack failed: %d %s", w.Code, w.Body.String())
	}

	var queueCount int64
	if err := f.h.db.Model(&model.NodeConfigPublish{}).Where("node_id = ?", endpoint.NodeID).Count(&queueCount).Error; err != nil || queueCount != 0 {
		t.Fatalf("expected publish queue cleared after pull ack, got count=%d err=%v", queueCount, err)
	}
	var deliveryState model.NodeCredentialDeliveryState
	if err := f.h.db.First(&deliveryState, endpoint.NodeID).Error; err != nil || deliveryState.ConfigSHA256 != desiredEnv.Data.DesiredConfigSHA256 {
		t.Fatalf("expected canonical delivery confirmation state, got %+v err=%v", deliveryState, err)
	}

	// 4. Subsequent poll with current_sha256 hits fast up_to_date path.
	req2 := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/zero/control/desired?source_id=node-%d&current_sha256=%s", endpoint.NodeID, desiredEnv.Data.DesiredConfigSHA256), nil)
	req2.Header.Set("Authorization", "Bearer "+apiKey)
	w = httptest.NewRecorder()
	f.h.ZeroControlDesiredHandler(w, req2)
	if w.Code != http.StatusOK {
		t.Fatalf("second desired failed: %d %s", w.Code, w.Body.String())
	}
	var desiredEnv2 struct {
		Data zeroControlDesiredResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &desiredEnv2); err != nil || !desiredEnv2.Data.UpToDate {
		t.Fatalf("expected up_to_date=true on second poll: %+v err=%v", desiredEnv2.Data, err)
	}

	// 5. Diagnostics succeed via control plane even though SSH is completely unconfigured.
	w = httptest.NewRecorder()
	f.h.NodeRuntimeDiagnosticsHandler(w, announcementRequest(http.MethodPost, fmt.Sprintf("/api/v1/nodes/%d/diagnostics", endpoint.NodeID), f.token, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("zero-SSH diagnostics failed: %d %s", w.Code, w.Body.String())
	}
	var diagEnv struct {
		Data nodeDiagnosticSnapshot `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &diagEnv); err != nil || diagEnv.Data.Source != "connector" || diagEnv.Data.Checks.SSH != nodeDiagnosticSkipped || diagEnv.Data.Checks.Zero != nodeDiagnosticHealthy || diagEnv.Data.Status != nodeDiagnosticHealthy {
		t.Fatalf("unexpected zero-SSH diagnostics snapshot: %+v err=%v", diagEnv.Data, err)
	}

	// 6. Verify Pull-active node defers cleanly in SSH worker instead of dialing SSH.
	node, err := f.h.loadNode(endpoint.NodeID)
	if err != nil || !f.h.isNodePullControlActive(node, time.Now().UTC()) || !nodeControlPullSupported(node) {
		t.Fatalf("expected node pull control active and supported: node=%+v err=%v", node, err)
	}

	// 7. Verify zero.event.v2 webhook envelope without config_revision is accepted.
	v2Body, _ := json.Marshal(map[string]any{
		"schema_id":           "zero.event.v2",
		"event_id":            "evt-v2-stats-1",
		"event_type":          "stats.sampled",
		"occurred_at_unix_ms": time.Now().UTC().UnixMilli(),
		"source_id":           fmt.Sprintf("node-%d", endpoint.NodeID),
		"core_instance_id":    "core-v2-1",
		"sequence":            1,
		"payload": map[string]any{
			"active_sessions": 2,
			"bytes_up":        512,
			"bytes_down":      1024,
		},
	})
	v2Req := httptest.NewRequest(http.MethodPost, "/api/zero/events", bytes.NewReader(v2Body))
	v2Req.Header.Set("Authorization", "Bearer "+apiKey)
	v2Req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	f.h.ZeroEventHandler(w, v2Req)
	if w.Code != http.StatusOK {
		t.Fatalf("zero.event.v2 envelope rejected: %d %s", w.Code, w.Body.String())
	}
}
