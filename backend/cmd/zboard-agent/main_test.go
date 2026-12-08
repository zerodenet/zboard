package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeRuntime struct {
	tel             BinaryTelemetry
	currentSHA      string
	reloadErr       error
	reloadCalls     int
	drainedCalls    int
	lastPrincipals  []string
	appliedPayloads [][]byte
}

func (f *fakeRuntime) BinaryTelemetry(context.Context) BinaryTelemetry { return f.tel }
func (f *fakeRuntime) CurrentConfigSHA256() string                     { return f.currentSHA }
func (f *fakeRuntime) ValidateAndReload(_ context.Context, runtimeConfig []byte, expectedSHA string) (RuntimeIdentity, string, error) {
	f.reloadCalls++
	if f.reloadErr != nil {
		return RuntimeIdentity{}, "validation error", f.reloadErr
	}
	f.appliedPayloads = append(f.appliedPayloads, append([]byte(nil), runtimeConfig...))
	f.currentSHA = expectedSHA
	return RuntimeIdentity{CoreInstanceID: "core-abc", ConfigRevision: 7}, "ok", nil
}
func (f *fakeRuntime) DrainRevokedPrincipals(_ context.Context, principals []string) (int, error) {
	f.drainedCalls++
	f.lastPrincipals = append([]string(nil), principals...)
	return len(principals), nil
}

func TestAgentSyncLifecycleAppliesDrainsAndAcksIdempotently(t *testing.T) {
	rawConfig := []byte("{\"inbounds\":[],\"outbounds\":[]}\n")
	sum := sha256.Sum256(rawConfig)
	desiredSHA := hex.EncodeToString(sum[:])

	var acks []ackRequest
	appliedOnPanel := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/zero/control/desired":
			if appliedOnPanel && r.URL.Query().Get("current_sha256") == desiredSHA {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": desiredResponse{
						SchemaID:            controlSchemaV1,
						NodeID:              12,
						UpToDate:            true,
						DesiredConfigSHA256: desiredSHA,
						PollIntervalSeconds: 7,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": desiredResponse{
					SchemaID:            controlSchemaV1,
					NodeID:              12,
					UpToDate:            false,
					DeploymentID:        99,
					DesiredConfigSHA256: desiredSHA,
					RuntimeConfig:       json.RawMessage(rawConfig),
					RevokedPrincipals:   []string{"revoked-u1"},
					PollIntervalSeconds: 5,
				},
			})
		case "/api/zero/control/ack":
			var req ackRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			acks = append(acks, req)
			if req.Status == "applied" {
				appliedOnPanel = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accepted": true}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	supported := true
	rt := &fakeRuntime{
		tel: BinaryTelemetry{Version: "0.2.0", BinarySHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", DeviceLoadSupported: &supported},
	}
	agent := &Agent{
		Cfg: Config{
			PanelURL:     srv.URL,
			NodeID:       12,
			APIKey:       "secret-key",
			PollInterval: 5 * time.Second,
		},
		Client:  srv.Client(),
		Runtime: rt,
	}

	// Pass 1: pulls desired config, validates/reloads, drains revoked principal, sends applied ack.
	wait, err := agent.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce #1: %v", err)
	}
	if wait != 5*time.Second || rt.reloadCalls != 1 || rt.drainedCalls != 1 || len(acks) != 1 {
		t.Fatalf("unexpected sync #1 state: wait=%v reload=%d drain=%d acks=%+v", wait, rt.reloadCalls, rt.drainedCalls, acks)
	}
	if acks[0].Status != "applied" || acks[0].AppliedConfigSHA256 != desiredSHA || !acks[0].ConnectionsDrained || acks[0].ClosedFlows != 1 || acks[0].CoreInstanceID != "core-abc" || acks[0].ConfigRevision != 7 {
		t.Fatalf("unexpected ack payload: %+v", acks[0])
	}

	// Pass 2: reports current_sha256 == desiredSHA, receives up_to_date with zero reload/ack.
	wait, err = agent.SyncOnce(context.Background())
	if err != nil {
		t.Fatalf("SyncOnce #2: %v", err)
	}
	if wait != 7*time.Second || rt.reloadCalls != 1 || len(acks) != 1 {
		t.Fatalf("expected idempotent up_to_date poll: wait=%v reload=%d acks=%d", wait, rt.reloadCalls, len(acks))
	}
}

func TestAgentReportsFailedAckWhenValidationOrReloadFails(t *testing.T) {
	rawConfig := []byte("{\"inbounds\":[]}\n")
	sum := sha256.Sum256(rawConfig)
	desiredSHA := hex.EncodeToString(sum[:])

	var gotAck ackRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/zero/control/desired":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": desiredResponse{
					SchemaID:            controlSchemaV1,
					NodeID:              5,
					UpToDate:            false,
					DeploymentID:        42,
					DesiredConfigSHA256: desiredSHA,
					RuntimeConfig:       json.RawMessage(rawConfig),
					PollIntervalSeconds: 5,
				},
			})
		case "/api/zero/control/ack":
			_ = json.NewDecoder(r.Body).Decode(&gotAck)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accepted": true}})
		}
	}))
	defer srv.Close()

	rt := &fakeRuntime{reloadErr: errors.New("zero validate failed: bad syntax")}
	agent := &Agent{
		Cfg:     Config{PanelURL: srv.URL, NodeID: 5, APIKey: "k", PollInterval: 5 * time.Second},
		Client:  srv.Client(),
		Runtime: rt,
	}
	if _, err := agent.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected error on reload failure")
	}
	if gotAck.Status != "failed" || gotAck.DeploymentID != 42 || gotAck.Error == "" {
		t.Fatalf("expected failed ack to be sent: %+v", gotAck)
	}
}
