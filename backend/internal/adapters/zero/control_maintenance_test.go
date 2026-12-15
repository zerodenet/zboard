package zero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// referenceMaintenanceServer models the exact frozen `maintenance.notify.v1`
// Zero-side contract over a real handoff directory (`binding.json`,
// `request.json`, `receipt.json`) so all 22 frozen acceptance cases and
// additional edge cases can be exercised through ZBoard's real ControlClient.
type referenceMaintenanceServer struct {
	mu             sync.Mutex
	dir            string
	enabled        bool
	boundURL       string
	boundSourceID  string
	sessionURL     string
	sessionSource  string
	version        string
	forceWriteFail bool
}

func newReferenceMaintenanceServer(t *testing.T) *referenceMaintenanceServer {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "v1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &referenceMaintenanceServer{
		dir:           dir,
		enabled:       true,
		boundURL:      "wss://panel.example.com/api/zero/control/ws",
		boundSourceID: "node-7",
		sessionURL:    "wss://panel.example.com/api/zero/control/ws",
		sessionSource: "node-7",
		version:       "0.0.3",
	}
	binding, _ := json.Marshal(map[string]string{"url": s.boundURL, "source_id": s.boundSourceID})
	if err := os.WriteFile(filepath.Join(dir, "binding.json"), binding, 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *referenceMaintenanceServer) writeReceipt(t *testing.T, opID, kind string, state MaintenanceStatus) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(map[string]string{
		"operation_id": opID,
		"kind":         kind,
		"state":        string(state),
	})
	if err := os.WriteFile(filepath.Join(s.dir, "receipt.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *referenceMaintenanceServer) corruptFile(t *testing.T, name string, payload []byte) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.WriteFile(filepath.Join(s.dir, name), payload, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *referenceMaintenanceServer) hasDuplicateKeys(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var check func() bool
	check = func() bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				seen := map[string]bool{}
				for dec.More() {
					kTok, err := dec.Token()
					if err != nil {
						return false
					}
					key, _ := kTok.(string)
					if seen[key] {
						return true
					}
					seen[key] = true
					if check() {
						return true
					}
				}
				_, _ = dec.Token()
			case '[':
				for dec.More() {
					if check() {
						return true
					}
				}
				_, _ = dec.Token()
			}
		}
		return false
	}
	return check()
}

func (s *referenceMaintenanceServer) readCurrentLocked() (reqID, reqKind string, state MaintenanceStatus, hasReq bool, errCode string) {
	reqPath := filepath.Join(s.dir, "request.json")
	recPath := filepath.Join(s.dir, "receipt.json")

	reqBytes, reqErr := os.ReadFile(reqPath)
	recBytes, recErr := os.ReadFile(recPath)
	if reqErr != nil && !os.IsNotExist(reqErr) {
		return "", "", "", false, MaintenanceErrInternal
	}
	if recErr != nil && !os.IsNotExist(recErr) {
		return "", "", "", false, MaintenanceErrInternal
	}
	if os.IsNotExist(reqErr) {
		if !os.IsNotExist(recErr) {
			// Orphan receipt without request -> internal corruption.
			return "", "", "", false, MaintenanceErrInternal
		}
		return "", "", "", false, ""
	}
	var reqDoc struct {
		OperationID string `json:"operation_id"`
		Kind        string `json:"kind"`
	}
	if json.Unmarshal(reqBytes, &reqDoc) != nil {
		return "", "", "", false, MaintenanceErrInternal
	}
	reqNum, err := ParseCanonicalMaintenanceOperationIDUint64(reqDoc.OperationID)
	if err != nil || ValidateMaintenanceKind(reqDoc.Kind) != nil {
		return "", "", "", false, MaintenanceErrInternal
	}
	if os.IsNotExist(recErr) {
		return reqDoc.OperationID, reqDoc.Kind, MaintenanceStatusAccepted, true, ""
	}
	var recDoc struct {
		OperationID string            `json:"operation_id"`
		Kind        string            `json:"kind"`
		State       MaintenanceStatus `json:"state"`
	}
	if json.Unmarshal(recBytes, &recDoc) != nil {
		return "", "", "", false, MaintenanceErrInternal
	}
	recNum, err := ParseCanonicalMaintenanceOperationIDUint64(recDoc.OperationID)
	if err != nil || ValidateMaintenanceKind(recDoc.Kind) != nil || !recDoc.State.IsValid() || recDoc.State == MaintenanceStatusAccepted {
		return "", "", "", false, MaintenanceErrInternal
	}
	if recNum > reqNum {
		// Receipt ahead of request -> internal corruption.
		return "", "", "", false, MaintenanceErrInternal
	}
	if recNum < reqNum {
		if !recDoc.State.AllowsNextOperation() {
			return "", "", "", false, MaintenanceErrInternal
		}
		// Earlier terminal receipt while newer request has no receipt yet -> accepted.
		return reqDoc.OperationID, reqDoc.Kind, MaintenanceStatusAccepted, true, ""
	}
	if recDoc.Kind != reqDoc.Kind {
		return "", "", "", false, MaintenanceErrInternal
	}
	return reqDoc.OperationID, reqDoc.Kind, recDoc.State, true, ""
}

func (s *referenceMaintenanceServer) handleRaw(rawFrame []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	var base struct {
		Type    string                     `json:"type"`
		ID      any                        `json:"id"`
		Method  string                     `json:"method"`
		Params  json.RawMessage            `json:"params"`
		Request map[string]json.RawMessage `json:"request"`
	}
	_ = json.Unmarshal(rawFrame, &base)

	errResp := func(code, msg string) []byte {
		b, _ := json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": s.version,
			"id":      base.ID,
			"ok":      false,
			"error":   map[string]any{"code": code, "message": msg},
		})
		return b
	}
	okResp := func(result any) []byte {
		b, _ := json.Marshal(map[string]any{
			"api_id":  "zero.api.v2",
			"version": s.version,
			"id":      base.ID,
			"ok":      true,
			"result":  result,
		})
		return b
	}

	if len(rawFrame) > MaintenanceMaxRequestBytes || s.hasDuplicateKeys(rawFrame) {
		return errResp(MaintenanceErrInvalidArgument, "invalid frame")
	}

	if base.Type == "query" {
		if _, ok := base.Request["capabilities"]; ok {
			features := []string{"control.connect.v1"}
			if s.enabled && s.sessionURL == s.boundURL && s.sessionSource == s.boundSourceID {
				features = append(features, MaintenanceNotifyCapability)
			}
			return okResp(map[string]any{
				"capabilities": map[string]any{
					"api_id":   "zero.api.v2",
					"features": features,
				},
			})
		}
		if rawQ, ok := base.Request[MaintenanceStatusMethod]; ok {
			if !s.enabled {
				return errResp(MaintenanceErrFeatureDisabled, "maintenance disabled")
			}
			if s.sessionURL != s.boundURL || s.sessionSource != s.boundSourceID {
				return errResp(MaintenanceErrPermissionDenied, "source mismatch")
			}
			var qMap map[string]any
			if json.Unmarshal(rawQ, &qMap) != nil || len(qMap) != 1 {
				return errResp(MaintenanceErrInvalidArgument, "invalid status query")
			}
			opID, ok := qMap["operation_id"].(string)
			if !ok {
				return errResp(MaintenanceErrInvalidArgument, "operation_id must be string")
			}
			if _, err := ParseCanonicalMaintenanceOperationIDUint64(opID); err != nil {
				return errResp(MaintenanceErrInvalidArgument, err.Error())
			}
			curID, curKind, curState, hasReq, errCode := s.readCurrentLocked()
			if errCode != "" {
				return errResp(errCode, "corrupted handoff state")
			}
			if !hasReq || curID != opID {
				return errResp(MaintenanceErrNotFound, "operation not found")
			}
			return okResp(map[string]any{
				MaintenanceStatusMethod: map[string]any{
					"operation_id": curID,
					"kind":         curKind,
					"state":        string(curState),
				},
			})
		}
		return errResp(MaintenanceErrUnsupported, "unsupported query")
	}

	if base.Type == "command" && base.Method == MaintenanceNotifyMethod {
		if !s.enabled {
			return errResp(MaintenanceErrFeatureDisabled, "maintenance disabled")
		}
		if s.sessionURL != s.boundURL || s.sessionSource != s.boundSourceID {
			return errResp(MaintenanceErrPermissionDenied, "unauthorized source")
		}
		var pMap map[string]any
		if json.Unmarshal(base.Params, &pMap) != nil || len(pMap) != 2 {
			return errResp(MaintenanceErrInvalidArgument, "unexpected params")
		}
		opID, ok := pMap["operation_id"].(string)
		if !ok {
			return errResp(MaintenanceErrInvalidArgument, "operation_id must be string")
		}
		reqNum, err := ParseCanonicalMaintenanceOperationIDUint64(opID)
		if err != nil {
			return errResp(MaintenanceErrInvalidArgument, err.Error())
		}
		kind, ok := pMap["kind"].(string)
		if !ok || ValidateMaintenanceKind(kind) != nil {
			return errResp(MaintenanceErrInvalidArgument, "unknown kind")
		}

		curID, curKind, curState, hasReq, errCode := s.readCurrentLocked()
		if errCode != "" {
			return errResp(errCode, "corrupted handoff state")
		}
		if hasReq {
			curNum, _ := ParseCanonicalMaintenanceOperationIDUint64(curID)
			if reqNum == curNum {
				if kind != curKind {
					return errResp(MaintenanceErrConflict, "kind mismatch")
				}
				return okResp(map[string]any{
					"accepted": true,
					"result": map[string]any{
						"operation_id": curID,
						"kind":         curKind,
						"state":        string(curState),
						"duplicate":    true,
					},
				})
			}
			if reqNum < curNum || !curState.AllowsNextOperation() {
				return errResp(MaintenanceErrConflict, "maintenance operation conflict")
			}
		}

		if s.forceWriteFail {
			return errResp(MaintenanceErrInternal, "disk write failure")
		}
		reqPayload, _ := json.Marshal(map[string]string{
			"operation_id": opID,
			"kind":         kind,
		})
		if err := os.WriteFile(filepath.Join(s.dir, "request.json"), reqPayload, 0o600); err != nil {
			return errResp(MaintenanceErrInternal, err.Error())
		}
		return okResp(map[string]any{
			"accepted": true,
			"result": map[string]any{
				"operation_id": opID,
				"kind":         kind,
				"state":        string(MaintenanceStatusAccepted),
				"duplicate":    false,
			},
		})
	}
	return errResp(MaintenanceErrUnsupported, "unsupported")
}

func (s *referenceMaintenanceServer) client() *ControlClient {
	return NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		raw, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		return s.handleRaw(raw), nil
	})
}

func TestMaintenanceNotifyV1StrictValidationAndCapabilities(t *testing.T) {
	// Capabilities: ONLY result.capabilities.features counts — build_features MUST NOT enable it.
	if (ControlCapabilities{BuildFeatures: []string{MaintenanceNotifyCapability}}).SupportsMaintenanceNotify() {
		t.Fatal("build_features must NEVER authorize maintenance.notify.v1")
	}
	if !(ControlCapabilities{Features: []string{"control.connect.v1", MaintenanceNotifyCapability}}).SupportsMaintenanceNotify() {
		t.Fatal("exact features entry maintenance.notify.v1 must be recognized")
	}

	// Canonical decimal ID validation (strictly 1..=18446744073709551615, no whitespace/sign/leading zeros).
	for _, valid := range []string{"1", "42", "18446744073709551615"} {
		if _, err := ParseCanonicalMaintenanceOperationIDUint64(valid); err != nil {
			t.Fatalf("expected valid operation_id %q, got err=%v", valid, err)
		}
	}
	for _, invalid := range []string{"", "0", "042", "+42", "-42", " 42", "42 ", "18446744073709551616", "abc"} {
		if _, err := ParseCanonicalMaintenanceOperationIDUint64(invalid); err == nil {
			t.Fatalf("expected invalid operation_id %q to be rejected", invalid)
		}
	}

	// Strict ACK rejection cases reported in acceptance review #2:
	// 1) empty result, 2) requested 42 got 41, 3) wrong kind, 4) missing duplicate, 5) first notify non-accepted.
	badNotifyPayloads := []struct {
		name   string
		result any
	}{
		{"empty_result", map[string]any{}},
		{"accepted_true_empty_inner", map[string]any{"accepted": true, "result": map[string]any{}}},
		{"mismatched_operation_id_41", map[string]any{"accepted": true, "result": map[string]any{"operation_id": "41", "kind": "kernel_update", "state": "accepted", "duplicate": false}}},
		{"wrong_kind", map[string]any{"accepted": true, "result": map[string]any{"operation_id": "42", "kind": "reboot", "state": "accepted", "duplicate": false}}},
		{"missing_duplicate_flag", map[string]any{"accepted": true, "result": map[string]any{"operation_id": "42", "kind": "kernel_update", "state": "accepted"}}},
		{"missing_state", map[string]any{"accepted": true, "result": map[string]any{"operation_id": "42", "kind": "kernel_update", "duplicate": false}}},
		{"first_notify_cannot_be_succeeded", map[string]any{"accepted": true, "result": map[string]any{"operation_id": "42", "kind": "kernel_update", "state": "succeeded", "duplicate": false}}},
	}
	for _, tc := range badNotifyPayloads {
		t.Run("reject_bad_notify/"+tc.name, func(t *testing.T) {
			client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
				return json.Marshal(map[string]any{
					"api_id": "zero.api.v2", "version": "0.0.3", "id": req["id"], "ok": true, "result": tc.result,
				})
			})
			if _, err := client.MaintenanceNotifyContext(context.Background(), "42", MaintenanceKindKernelUpdate); !errors.Is(err, ErrControlEvidence) {
				t.Fatalf("case %s: expected ErrControlEvidence, got %v", tc.name, err)
			}
		})
	}

	// Verify duplicate=true is recognized accurately.
	dupClient := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
		return json.Marshal(map[string]any{
			"api_id": "zero.api.v2", "version": "0.0.3", "id": req["id"], "ok": true,
			"result": map[string]any{
				"accepted": true,
				"result": map[string]any{
					"operation_id": "42",
					"kind":         "kernel_update",
					"state":        "running",
					"duplicate":    true,
				},
			},
		})
	})
	dupSnap, err := dupClient.MaintenanceNotifyContext(context.Background(), "42", MaintenanceKindKernelUpdate)
	if err != nil || !dupSnap.Duplicate || dupSnap.Status != MaintenanceStatusRunning {
		t.Fatalf("expected duplicate=true state=running, got %+v err=%v", dupSnap, err)
	}

	// Strict status query rejection cases: empty, mismatched op_id, invalid kind, invalid state.
	badStatusPayloads := []struct {
		name   string
		result any
	}{
		{"empty", map[string]any{}},
		{"mismatched_id", map[string]any{"operation_id": "41", "kind": "kernel_update", "state": "running"}},
		{"wrong_kind", map[string]any{"operation_id": "42", "kind": "other", "state": "running"}},
		{"invalid_state_unknown", map[string]any{"operation_id": "42", "kind": "kernel_update", "state": "unknown"}},
	}
	for _, tc := range badStatusPayloads {
		t.Run("reject_bad_status/"+tc.name, func(t *testing.T) {
			client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
				return json.Marshal(map[string]any{
					"api_id": "zero.api.v2", "version": "0.0.3", "id": req["id"], "ok": true,
					"result": map[string]any{MaintenanceStatusMethod: tc.result},
				})
			})
			if _, err := client.MaintenanceStatusContext(context.Background(), "42"); !errors.Is(err, ErrControlEvidence) {
				t.Fatalf("case %s: expected ErrControlEvidence, got %v", tc.name, err)
			}
		})
	}
}

// TestMaintenanceNotifyV1Shared22AcceptanceCases verifies all 22 frozen shared
// contract cases plus concurrency, duplicate JSON keys, restart, disk error,
// and legacy compatibility.
func TestMaintenanceNotifyV1Shared22AcceptanceCases(t *testing.T) {
	ctx := context.Background()

	// 01. Empty dir first notify 42 -> accepted, duplicate=false.
	srv := newReferenceMaintenanceServer(t)
	client := srv.client()
	snap, err := client.MaintenanceNotifyContext(ctx, "42", MaintenanceKindKernelUpdate)
	if err != nil || snap.Status != MaintenanceStatusAccepted || snap.Duplicate || snap.OperationID != "42" {
		t.Fatalf("case 01 failed: snap=%+v err=%v", snap, err)
	}

	// 04. Duplicate notify accepted 42 -> accepted, duplicate=true.
	snap, err = client.MaintenanceNotifyContext(ctx, "42", MaintenanceKindKernelUpdate)
	if err != nil || snap.Status != MaintenanceStatusAccepted || !snap.Duplicate {
		t.Fatalf("case 04 failed: snap=%+v err=%v", snap, err)
	}

	// 02. Query running 42 -> running.
	srv.writeReceipt(t, "42", MaintenanceKindKernelUpdate, MaintenanceStatusRunning)
	snap, err = client.MaintenanceStatusContext(ctx, "42")
	if err != nil || snap.Status != MaintenanceStatusRunning || snap.OperationID != "42" {
		t.Fatalf("case 02 failed: snap=%+v err=%v", snap, err)
	}

	// 03. While 42 running, notify 43 -> conflict.
	if _, err := client.MaintenanceNotifyContext(ctx, "43", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrConflict {
		t.Fatalf("case 03 expected conflict, got %v", err)
	}

	// 05-09. Duplicate notify for running, succeeded, rolled_back, failed, rollback_failed -> original state + duplicate=true.
	for idx, st := range []MaintenanceStatus{
		MaintenanceStatusRunning,
		MaintenanceStatusSucceeded,
		MaintenanceStatusRolledBack,
		MaintenanceStatusFailed,
		MaintenanceStatusRollbackFailed,
	} {
		srv.writeReceipt(t, "42", MaintenanceKindKernelUpdate, st)
		snap, err = client.MaintenanceNotifyContext(ctx, "42", MaintenanceKindKernelUpdate)
		if err != nil || snap.Status != st || !snap.Duplicate {
			t.Fatalf("case %02d (%s) failed: snap=%+v err=%v", 5+idx, st, snap, err)
		}
	}

	// 20. While 42 is rollback_failed, notify 43 -> conflict.
	if _, err := client.MaintenanceNotifyContext(ctx, "43", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrConflict {
		t.Fatalf("case 20 expected conflict on rollback_failed, got %v", err)
	}

	// 18. After 42 succeeded, notify 41 -> conflict.
	srv.writeReceipt(t, "42", MaintenanceKindKernelUpdate, MaintenanceStatusSucceeded)
	if _, err := client.MaintenanceNotifyContext(ctx, "41", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrConflict {
		t.Fatalf("case 18 expected conflict on smaller id 41, got %v", err)
	}

	// 19. Query non-existent task 99 -> not_found.
	if _, err := client.MaintenanceStatusContext(ctx, "99"); MaintenanceErrorCode(err) != MaintenanceErrNotFound {
		t.Fatalf("case 19 expected not_found, got %v", err)
	}

	// 22. After 42 succeeded, notify 43 -> accepted, duplicate=false.
	snap, err = client.MaintenanceNotifyContext(ctx, "43", MaintenanceKindKernelUpdate)
	if err != nil || snap.Status != MaintenanceStatusAccepted || snap.Duplicate || snap.OperationID != "43" {
		t.Fatalf("case 22 failed: snap=%+v err=%v", snap, err)
	}

	// 10-15. Wire-level invalid_argument checks ("042", numeric 42, "0", overflow, unknown kind, extra param, duplicate keys).
	invalidFrames := []struct {
		label string
		frame string
	}{
		{"10_leading_zero", `{"type":"command","id":10,"method":"maintenance.notify","params":{"operation_id":"042","kind":"kernel_update"}}`},
		{"11_numeric_id", `{"type":"command","id":11,"method":"maintenance.notify","params":{"operation_id":42,"kind":"kernel_update"}}`},
		{"12_zero_id", `{"type":"command","id":12,"method":"maintenance.notify","params":{"operation_id":"0","kind":"kernel_update"}}`},
		{"13_u64_overflow", `{"type":"command","id":13,"method":"maintenance.notify","params":{"operation_id":"18446744073709551616","kind":"kernel_update"}}`},
		{"14_unknown_kind", `{"type":"command","id":14,"method":"maintenance.notify","params":{"operation_id":"44","kind":"reboot"}}`},
		{"15_extra_param", `{"type":"command","id":15,"method":"maintenance.notify","params":{"operation_id":"44","kind":"kernel_update","extra":true}}`},
		{"extra_dup_keys", `{"type":"command","id":16,"method":"maintenance.notify","params":{"operation_id":"44","operation_id":"45","kind":"kernel_update"}}`},
	}
	for _, tc := range invalidFrames {
		var resp struct {
			OK    bool `json:"ok"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(srv.handleRaw([]byte(tc.frame)), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code != MaintenanceErrInvalidArgument {
			t.Fatalf("case %s expected invalid_argument, got %+v", tc.label, resp)
		}
	}

	// 16. Wrong source -> permission_denied.
	srv.sessionSource = "node-999"
	if _, err := client.MaintenanceNotifyContext(ctx, "43", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrPermissionDenied {
		t.Fatalf("case 16 expected permission_denied, got %v", err)
	}
	srv.sessionSource = srv.boundSourceID

	// 17. Feature disabled -> feature_disabled (and capabilities does not advertise maintenance.notify.v1).
	srv.enabled = false
	caps, err := client.CapabilitiesContext(ctx)
	if err != nil || caps.SupportsMaintenanceNotify() {
		t.Fatalf("case 17 expected capabilities without maintenance.notify.v1, got %+v err=%v", caps, err)
	}
	if _, err := client.MaintenanceNotifyContext(ctx, "43", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrFeatureDisabled {
		t.Fatalf("case 17 expected feature_disabled, got %v", err)
	}
	srv.enabled = true

	// 21. Corrupted handoff record -> internal.
	srv.corruptFile(t, "receipt.json", []byte("{not-json"))
	if _, err := client.MaintenanceStatusContext(ctx, "43"); MaintenanceErrorCode(err) != MaintenanceErrInternal {
		t.Fatalf("case 21 expected internal on corrupted receipt, got %v", err)
	}

	// Disk write failure -> internal.
	srvFresh := newReferenceMaintenanceServer(t)
	srvFresh.forceWriteFail = true
	if _, err := srvFresh.client().MaintenanceNotifyContext(ctx, "1", MaintenanceKindKernelUpdate); MaintenanceErrorCode(err) != MaintenanceErrInternal {
		t.Fatalf("expected internal on disk write failure, got %v", err)
	}

	// Process restart preserves persisted request.json + receipt.json.
	srvFresh.forceWriteFail = false
	if _, err := srvFresh.client().MaintenanceNotifyContext(ctx, "50", MaintenanceKindKernelUpdate); err != nil {
		t.Fatal(err)
	}
	srvFresh.writeReceipt(t, "50", MaintenanceKindKernelUpdate, MaintenanceStatusRunning)
	restarted := &referenceMaintenanceServer{
		dir:           srvFresh.dir,
		enabled:       true,
		boundURL:      srvFresh.boundURL,
		boundSourceID: srvFresh.boundSourceID,
		sessionURL:    srvFresh.sessionURL,
		sessionSource: srvFresh.sessionSource,
		version:       srvFresh.version,
	}
	afterRestart, err := restarted.client().MaintenanceStatusContext(ctx, "50")
	if err != nil || afterRestart.Status != MaintenanceStatusRunning {
		t.Fatalf("expected state preserved across restart, got %+v err=%v", afterRestart, err)
	}

	// Concurrent notifications for same op ID serialize cleanly: exactly 1 non-duplicate, rest duplicate.
	srvConc := newReferenceMaintenanceServer(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	nonDupCount := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := srvConc.client().MaintenanceNotifyContext(ctx, "77", MaintenanceKindKernelUpdate)
			if err != nil {
				t.Errorf("concurrent notify failed: %v", err)
				return
			}
			mu.Lock()
			if !res.Duplicate {
				nonDupCount++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if nonDupCount != 1 {
		t.Fatalf("expected exactly 1 non-duplicate notify under concurrency, got %d", nonDupCount)
	}

	// Verify canonical ID formatting helper up to max uint64.
	if got := CanonicalMaintenanceOperationIDUint64(18446744073709551615); got != strconv.FormatUint(^uint64(0), 10) {
		t.Fatalf("unexpected max uint64 canonical id: %q", got)
	}
}
