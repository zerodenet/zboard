package zero

import (
	"encoding/json"
	"net/netip"
	"slices"
)

// The HTTP form accepts several destination spellings. Zero takes one target
// and separate pre-resolved addresses, and calls the transport "protocol".
type traceCommand struct {
	TraceRouteParams
	Target     string `json:"target"`
	Protocol   string `json:"protocol,omitempty"`
	InboundTag string `json:"inbound_tag,omitempty"`
}

func (p TraceRouteParams) command() traceCommand {
	target := p.Host
	if target == "" {
		target = p.Domain
	}
	if target == "" {
		target = p.IP
	}
	if target == "" {
		target = p.SNI
	}
	if p.IP != "" && p.IP != target && !slices.Contains(p.ResolvedIPs, p.IP) {
		p.ResolvedIPs = append(slices.Clone(p.ResolvedIPs), p.IP)
	}
	out := traceCommand{Target: target, Protocol: p.Network, InboundTag: p.Inbound}
	p.Host, p.Domain, p.IP, p.Network, p.Inbound = "", "", "", "", ""
	out.TraceRouteParams = p
	return out
}

func (out *TraceRouteResult) decodeRoute(target map[string]any) {
	switch v := target["route_action"].(type) {
	case string:
		out.Action = v
	case map[string]any:
		if tag, ok := v["route"].(string); ok {
			out.Action = "route"
			out.Outbound = tag
		}
	}
	if rule, ok := target["matched_rule"].(map[string]any); ok {
		if idx, ok := rule["index"].(float64); ok && idx >= 0 && float64(int(idx)) == idx {
			i := int(idx)
			out.MatchedRuleIndex = &i
		}
	}
}

// Decode canonical query records and flow events at the wire boundary.
// Flat legacy records remain readable. The HTTP representation stays stable.
func (r *FlowRecord) UnmarshalJSON(data []byte) error {
	type flat FlowRecord
	type endpoint struct {
		Tag string `json:"tag"`
	}
	var wire struct {
		flat
		Inbound  endpoint `json:"inbound"`
		Outbound endpoint `json:"outbound"`
		Target   *struct {
			Host        string `json:"host"`
			Port        uint16 `json:"port"`
			ResolvedIP  string `json:"resolved_ip"`
			SniffedHost string `json:"sniffed_host"`
		} `json:"target"`
		Route struct {
			Action string `json:"action"`
			Target string `json:"target"`
		} `json:"route"`
		Path struct {
			Outbound endpoint `json:"outbound"`
		} `json:"path"`
		Timing struct {
			Start    *int64 `json:"started_at_unix_ms"`
			Activity *int64 `json:"last_activity_at_unix_ms"`
			End      *int64 `json:"ended_at_unix_ms"`
		} `json:"timing"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = FlowRecord(wire.flat)
	if wire.Inbound.Tag != "" {
		r.InboundTag = wire.Inbound.Tag
	}
	if wire.Path.Outbound.Tag != "" {
		r.OutboundTag = wire.Path.Outbound.Tag
	} else if wire.Outbound.Tag != "" {
		r.OutboundTag = wire.Outbound.Tag
	} else if r.OutboundTag == "" && wire.Route.Target != "" {
		r.OutboundTag = wire.Route.Target
	}
	if wire.Route.Action != "" {
		r.RuleAction = wire.Route.Action
	}
	if t := wire.Target; t != nil {
		dst := &FlowDestination{Host: t.Host, Port: t.Port, IP: t.ResolvedIP}
		if t.SniffedHost != "" {
			dst.Domain = t.SniffedHost
		} else if _, err := netip.ParseAddr(t.Host); err != nil {
			dst.Domain = t.Host
		} else if dst.IP == "" {
			dst.IP = t.Host
		}
		r.Destination = dst
	}
	if r.Auth != nil && len(r.Auth.Attributes) > 0 {
		if r.Auth.User == "" {
			if user := r.Auth.Attributes["user"]; user != "" {
				r.Auth.User = user
			} else if username := r.Auth.Attributes["username"]; username != "" {
				r.Auth.User = username
			}
		}
		if r.Auth.Principal == "" {
			if principal := r.Auth.Attributes["principal"]; principal != "" {
				r.Auth.Principal = principal
			} else if subject := r.Auth.Attributes["subject"]; subject != "" {
				r.Auth.Principal = subject
			}
		}
	}
	if wire.Timing.Start != nil {
		r.StartedAtUnixMS = wire.Timing.Start
	}
	if wire.Timing.Activity != nil {
		r.UpdatedAtUnixMS = wire.Timing.Activity
	}
	if wire.Timing.End != nil {
		r.ClosedAtUnixMS = wire.Timing.End
	}
	return nil
}

func (e *ControlFlowEntry) UnmarshalJSON(data []byte) error {
	var envelope struct {
		Record *FlowRecord `json:"record"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	e.Record = envelope.Record
	if e.Record == nil {
		var flat FlowRecord
		if err := json.Unmarshal(data, &flat); err != nil {
			return err
		}
		if flat.FlowID != "" {
			e.Record = &flat
		}
	}
	return nil
}
