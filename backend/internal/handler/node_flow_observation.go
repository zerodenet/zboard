package handler

import (
	"context"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
)

type listenerCounts struct {
	Ready int `json:"ready"`
	Total int `json:"total"`
}
type nodeFlowObservation struct {
	Stats              *zeroadapter.FlowStats `json:"stats,omitempty"`
	Listeners          *listenerCounts        `json:"listeners,omitempty"`
	Failed             []string               `json:"failed,omitempty"`
	SubscriptionCounts *map[uint]uint64       `json:"subscription_counts,omitempty"`
	Unresolved         uint64                 `json:"unresolved_flows,omitempty"`
	principals         map[string]uint64
	detailsAvailable   bool
}

func (o nodeFlowObservation) live() bool {
	return o.detailsAvailable || o.Stats != nil || o.principals != nil
}

func readFlowObservation(ctx context.Context, c *zeroadapter.ControlClient, limit int, instance string) ([]zeroadapter.FlowRecord, []zeroadapter.FlowRecord, nodeFlowObservation) {
	var o nodeFlowObservation
	active, aErr := c.ActiveFlowsContext(ctx, limit, nil)
	recent, rErr := c.RecentFlowsContext(ctx, limit, nil)
	o.detailsAvailable = aErr == nil || rErr == nil
	if aErr != nil {
		o.Failed = append(o.Failed, "active_flows")
	}
	if rErr != nil {
		o.Failed = append(o.Failed, "recent_flows")
	}
	var stats zeroadapter.FlowStats
	if err := c.QueryContext(ctx, "stats", struct{}{}, &stats); err == nil && stats.Active != nil {
		o.Stats = &stats
	} else {
		o.Failed = append(o.Failed, "stats")
	}
	health, err := c.HealthContext(ctx)
	if err != nil || health.CoreInstanceID == "" {
		o.Failed = append(o.Failed, "health")
	} else {
		if instance != "" && health.CoreInstanceID != instance {
			return nil, nil, nodeFlowObservation{Failed: []string{"instance"}}
		}
		instance = health.CoreInstanceID
		if len(health.InboundListeners) > 0 {
			o.Listeners = &listenerCounts{Total: len(health.InboundListeners)}
			for _, l := range health.InboundListeners {
				if l.IsListeningReady() {
					o.Listeners.Ready++
				}
			}
		}
	}
	o.principals, err = c.PrincipalCounts(ctx, instance)
	if err != nil {
		o.Failed = append(o.Failed, "principal_flows")
	}
	return active, recent, o
}

// Resolve the entire registry independently of the limited and filtered lists.
// Never assign a principal by IP or infer an inbound from a sample.
func (o *nodeFlowObservation) resolveCounts(e *nodeFlowEnricher) {
	if o.principals == nil || !e.canViewIdentity {
		return
	}
	counts := map[uint]uint64{}
	for key, n := range o.principals {
		if n == 0 {
			continue
		}
		identity := e.resolveIdentity(zeroadapter.FlowRecord{Auth: &zeroadapter.FlowAuth{PrincipalKey: key}})
		if id := identity.SubscriptionID; id != nil && *id > 0 {
			counts[*id] += n
		} else {
			o.Unresolved += n
		}
	}
	o.SubscriptionCounts = &counts
}
