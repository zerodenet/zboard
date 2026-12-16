package networkstore

import (
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestMaintenanceBootstrapAndCompletionRespectOperationOwnership(t *testing.T) {
	storage, actor, node, _ := kernelReconciliationFixture(t)
	store := NewMaintenance(storage.DB)
	ctx := t.Context()
	now := time.Now().UTC()
	live := healthyKernelProbe()
	op := model.NodeOperation{NodeID: node.ID, RequestedBy: actor.ID, OperationType: "install", Status: "running", Phase: "staging", DesiredVersion: live.Version, DesiredSHA256: live.BinarySHA256, StartedAt: &now}
	second := op
	if err := store.BeginBootstrap(ctx, &op, live, live.ConfigSHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := store.BeginBootstrap(ctx, &second, live, live.ConfigSHA256, now); err == nil {
		t.Fatal("replaced an active installation")
	}
	report := network.KernelMaintenanceResult{Status: "succeeded", InstalledVersion: live.Version, InstalledSHA256: live.BinarySHA256, AppliedConfigSHA256: live.ConfigSHA256}
	different := live
	different.BinarySHA256 = strings.Repeat("b", 64)
	if err := store.Finalize(ctx, op, report, different, now); err == nil {
		t.Fatal("wrong running digest was committed")
	}
	var stored model.NodeOperation
	if err := store.Operation(ctx, op.ID, &stored); err != nil || stored.Status != "running" {
		t.Fatalf("unexpected state after rejected evidence: %+v %v", stored, err)
	}
	if err := store.Finalize(ctx, op, report, live, now); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkUnknown(ctx, op, "late timeout"); err != nil {
		t.Fatal(err)
	}
	if err := store.Operation(ctx, op.ID, &stored); err != nil || stored.Status != "succeeded" {
		t.Fatalf("terminal state changed: %+v %v", stored, err)
	}
}
