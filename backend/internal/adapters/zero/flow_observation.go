package zero

import (
	"context"
	"strings"
)

// Zero reports bytes per second. Missing fields are not measured zeroes.
type FlowThroughput struct {
	Upload    *uint64 `json:"upload_bps,omitempty"`
	Download  *uint64 `json:"download_bps,omitempty"`
	SampledAt *int64  `json:"sampled_at_unix_ms,omitempty"`
}

type FlowStats struct {
	Active   *uint64 `json:"active_sessions,omitempty"`
	Upload   *uint64 `json:"upload_bps,omitempty"`
	Download *uint64 `json:"download_bps,omitempty"`
	Since    *int64  `json:"since_unix_ms,omitempty"`
}

// Principal keys are private. Only return the validated set to the local resolver.
func (c *ControlClient) PrincipalCounts(ctx context.Context, instance string) (map[string]uint64, error) {
	var snapshot struct {
		Core       string  `json:"core_instance_id"`
		Revision   *uint64 `json:"session_registry_revision"`
		Principals []struct {
			Key        string  `json:"principal_key"`
			Count      *uint64 `json:"active_flows"`
			Transition *uint64 `json:"last_transition_revision"`
		} `json:"principals"`
	}
	if err := c.QueryContext(ctx, "principal_flows", struct{}{}, &snapshot); err != nil {
		return nil, err
	}
	if instance == "" || snapshot.Core != instance || snapshot.Revision == nil || snapshot.Principals == nil {
		return nil, ErrControlEvidence
	}
	counts := make(map[string]uint64, len(snapshot.Principals))
	for _, p := range snapshot.Principals {
		if _, duplicate := counts[p.Key]; duplicate || strings.TrimSpace(p.Key) == "" || p.Count == nil || (p.Transition != nil && *p.Transition > *snapshot.Revision) {
			return nil, ErrControlEvidence
		}
		counts[p.Key] = *p.Count
	}
	return counts, nil
}
