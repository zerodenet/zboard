package zero

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrFlowControlUnavailable = errors.New("native connection control is unavailable")
	ErrFlowControlEvidence    = errors.New("native connection control evidence is incomplete or changed")
	ErrFlowControlPending     = errors.New("native connection closure remains unconfirmed")
)

// FlowRevocationGuard rechecks authoritative authorization immediately before
// invoking close. Implementations must fence concurrent entitlement changes
// until close returns. Principals may be protocol secrets: never log them.
type FlowRevocationGuard func(context.Context, string, func() error) (bool, error)

type FlowControlResult struct{ ExaminedPrincipals, CloseCommands, ConfirmedClosed int }

type nativeControlFlow struct {
	Record *struct {
		ID    string `json:"flow_id"`
		State string `json:"state"`
		Auth  *struct {
			Principal string `json:"principal_key"`
		} `json:"auth"`
	} `json:"record"`
}

// DrainRevokedFlows consumes the existing native API on one continuous
// stream connection (e.g. SSH stream-local to `/run/zerodenet/control.sock`).
func DrainRevokedFlows(ctx context.Context, conn io.ReadWriteCloser, confirmConfiguration func(context.Context) error, guard FlowRevocationGuard) (FlowControlResult, error) {
	if conn == nil {
		return FlowControlResult{}, ErrFlowControlUnavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return DrainRevokedFlowsWithClient(ctx, NewControlClient(conn), confirmConfiguration, guard)
}

// DrainRevokedFlowsWithClient consumes the native Zero control API over any
// established ControlClient (SSH stream-local or outbound reverse control link).
// It neither applies configuration nor infers delivery from health.
// confirmConfiguration must verify the expected configuration separately; health
// brackets that check solely to fence process/configuration changes.
func DrainRevokedFlowsWithClient(ctx context.Context, c *ControlClient, confirmConfiguration func(context.Context) error, guard FlowRevocationGuard) (FlowControlResult, error) {
	var result FlowControlResult
	if c == nil || confirmConfiguration == nil || guard == nil {
		return result, ErrFlowControlUnavailable
	}
	health, err := c.HealthContext(ctx)
	if err != nil {
		return result, mapFlowControlError(err)
	}
	if err = confirmConfiguration(ctx); err != nil {
		return result, err
	}
	if err = c.SameHealthContext(ctx, health); err != nil {
		return result, mapFlowControlError(err)
	}
	var registry struct {
		Core       string  `json:"core_instance_id"`
		Revision   *uint64 `json:"session_registry_revision"`
		Principals []struct {
			Key   string  `json:"principal_key"`
			Count *uint64 `json:"active_flows"`
		} `json:"principals"`
	}
	if err = c.QueryContext(ctx, "principal_flows", struct{}{}, &registry); err != nil {
		return result, mapFlowControlError(err)
	}
	if registry.Core != health.CoreInstanceID || registry.Revision == nil || registry.Principals == nil || len(registry.Principals) > 4096 {
		return result, ErrFlowControlEvidence
	}
	for _, principal := range registry.Principals {
		if principal.Count == nil {
			return result, ErrFlowControlEvidence
		}
		if *principal.Count == 0 {
			continue
		}
		if principal.Key == "" {
			return result, ErrFlowControlEvidence
		}
		result.ExaminedPrincipals++
		forbidden, err := guard(ctx, principal.Key, func() error { return nil })
		if err != nil {
			return result, err
		}
		if !forbidden {
			continue
		}
		// No offset exists in this native API. Drain bounded, principal-filtered
		// batches and query again; never call an incomplete node-wide page complete.
		issued := make(map[string]bool)
		for batch := 0; ; batch++ {
			if batch >= 8 {
				return result, ErrFlowControlPending
			}
			if err := ctx.Err(); err != nil {
				return result, err
			}
			flows, err := activeFlowsAfterClose(ctx, c, principal.Key, issued)
			if err != nil {
				return result, err
			}
			if err := c.SameHealthContext(ctx, health); err != nil {
				return result, mapFlowControlError(err)
			}
			if len(flows) == 0 {
				result.ConfirmedClosed += len(issued)
				break
			}
			for _, flow := range flows {
				if flow.Record == nil || flow.Record.ID == "" || flow.Record.Auth == nil || flow.Record.Auth.Principal != principal.Key || (flow.Record.State != "active" && flow.Record.State != "opening") {
					return result, ErrFlowControlEvidence
				}
				if issued[flow.Record.ID] {
					return result, ErrFlowControlPending
				}
				closed := false
				_, err := guard(ctx, principal.Key, func() error {
					if err := c.SameHealthContext(ctx, health); err != nil {
						return mapFlowControlError(err)
					}
					if result.CloseCommands >= 512 {
						return ErrFlowControlPending
					}
					result.CloseCommands++
					if err := c.CommandContext(ctx, "flows.close", map[string]string{"flow_id": flow.Record.ID}); err != nil {
						return mapFlowControlError(err)
					}
					issued[flow.Record.ID] = true
					closed = true
					return nil
				})
				if err != nil {
					return result, err
				}
				if !closed {
					return result, ErrFlowControlPending
				}
			}
			// Only an empty principal-filtered query proves there are no remaining
			// flows. A truncated/reordered page cannot confirm any missing ID.
		}
	}
	return result, mapFlowControlError(c.SameHealthContext(ctx, health))
}

// Native cancellation is asynchronous. Recheck without replaying a command
// while that exact flow is still observed. A timeout retains pending work.
func activeFlowsAfterClose(ctx context.Context, c *ControlClient, principal string, issued map[string]bool) ([]nativeControlFlow, error) {
	deadline := time.Now().Add(time.Second)
	for {
		var flows []nativeControlFlow
		err := c.QueryContext(ctx, "active_flows", map[string]any{"limit": 64, "filter": map[string]string{"principal_key": principal}}, &flows)
		if err != nil {
			return nil, mapFlowControlError(err)
		}
		if len(flows) > 64 {
			return nil, ErrFlowControlEvidence
		}
		outstanding := false
		for _, flow := range flows {
			if flow.Record != nil && issued[flow.Record.ID] {
				outstanding = true
			}
		}
		if !outstanding {
			return flows, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrFlowControlPending
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func mapFlowControlError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrControlUnavailable):
		return ErrFlowControlUnavailable
	case errors.Is(err, ErrControlEvidence):
		return ErrFlowControlEvidence
	case errors.Is(err, ErrControlTransport):
		return ErrFlowControlPending
	default:
		return err
	}
}
