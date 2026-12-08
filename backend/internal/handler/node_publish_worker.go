package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/zerodenet/zboard/backend/internal/application"
	capabilityjobs "github.com/zerodenet/zboard/backend/internal/capabilities/jobs"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
)

const nodePublishPollInterval = 5 * time.Second

// StartNodePublishWorker always scans durable state on startup, even when no
// request has been enqueued in this process. The shared jobs runtime owns
// polling; producers only persist intent and never signal a private scheduler.
func (h *handlers) StartNodePublishWorker() { h.startNodePublishWorker(h.publishQueuedNode) }

func (h *handlers) publishQueuedNode(ctx context.Context, item model.NodeConfigPublish) error {
	target, active, err := h.services.NodePublicationTargets().Resolve(ctx, publicationCapability(item))
	if err != nil {
		return err
	}
	if !active {
		if item.Phase == "connections" {
			return network.ErrConnectionRevocationPending
		}
		return nil
	}
	// If the node is actively managed by the zero-SSH Pull control plane (or is a
	// pull-only node with no SSH configured), defer cleanly so the Pull agent
	// handles config application & local UDS flow draining without SSH dialing.
	if node, loadErr := h.loadNodeContext(ctx, target.NodeID); loadErr == nil {
		if h.isNodePullControlActive(node, time.Now().UTC()) {
			return network.ErrKernelOperationRunning
		}
		if node.ControlPullLastSeenAt != nil && h.validateNodeSSH(node) != nil {
			return network.ErrKernelOperationRunning
		}
	}
	ctx, releaseSSH := withSharedNodeSSH(ctx, target.NodeID)
	defer releaseSSH()
	sha := item.AppliedConfigSHA256
	if item.Phase != "connections" {
		deployment, _, publishErr := h.publishNodeConfigForNode(ctx, target.NodeID, target.EndpointID, target.RequestedBy)
		if publishErr != nil {
			return publishErr
		}
		sha = deployment.AppliedConfigSHA256
		advanced, advanceErr := h.services.MarkPublicationConfigurationApplied(ctx, publicationCapability(item), sha)
		if advanceErr != nil {
			return advanceErr
		}
		if !advanced {
			return network.ErrKernelOperationRunning
		}
	}
	return h.revokeNodeConnections(ctx, target.NodeID, sha)
}

func (h *handlers) startNodePublishWorker(publish func(context.Context, model.NodeConfigPublish) error) {
	h.startPeriodicJob(application.PeriodicJob{
		ID: "node_publication_recovery", Name: "未结束配置发布恢复", Interval: time.Minute,
		Timeout: 15 * time.Second, Immediate: true, RetryFailures: true,
		ReconcileAfterLoss: true, CompactHistory: true,
		Run: func(ctx context.Context) error {
			_, err := h.services.RecoverNodePublications(ctx, time.Now().UTC())
			return err
		},
	})
	for index := 0; index < nodeConfigPublishWorkerCount; index++ {
		id := fmt.Sprintf("node_publish_%d", index)
		h.startScheduledJob(id, nodePublishPollInterval, func(ctx context.Context) error {
			item, ok, err := h.services.NodePublication(nil).Claim(ctx, time.Now().UTC())
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			modelItem := publicationModel(item)
			if err := h.executeNodePublish(ctx, modelItem, func(ctx context.Context) error { return publish(ctx, modelItem) }); err != nil {
				return err
			}
			return capabilityjobs.ErrContinue
		})
	}
}
func (h *handlers) CloseNodePublishWorker() {
	h.closeScheduledJob("node_publication_recovery")
	for index := 0; index < nodeConfigPublishWorkerCount; index++ {
		h.closeScheduledJob(fmt.Sprintf("node_publish_%d", index))
	}
}

func (h *handlers) executeNodePublish(parent context.Context, item model.NodeConfigPublish, publish func(context.Context) error) (failure error) {
	finishObservation := h.observeJob("node_publish", "queue", nodePublishPollInterval, nodeConfigPublishWorkerCount)
	returned := false
	defer func() {
		if !returned {
			finishObservation(errors.New("job handler did not return; result requires verification"))
			return
		}
		finishObservation(failure)
	}()
	executor := publicationExecutorFunc(func(ctx context.Context, _ network.Publication) error { return publish(ctx) })
	failure = h.services.NodePublication(executor).Execute(parent, publicationCapability(item))
	if errors.Is(failure, network.ErrPublicationLeaseLost) || errors.Is(failure, network.ErrPublicationFinalize) {
		log.Printf("retain node publication for lease recovery: node_id=%d error=%v", item.NodeID, failure)
	} else if failure != nil {
		log.Printf("node publication scheduled for retry: node_id=%d error=%v", item.NodeID, failure)
	}
	returned = true
	return failure
}

type publicationExecutorFunc func(context.Context, network.Publication) error

func (f publicationExecutorFunc) PublishNodeConfiguration(ctx context.Context, item network.Publication) error {
	return f(ctx, item)
}
