package zero

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const EventProbeHeader = "X-ZBoard-Event-Probe"

//go:embed event_probe.py
var eventProbeScript string

// Build a separate, short-lived connector, without business listeners, control,
// production storage, subscription credentials or unrelated pool probes.
func EventProbeDocument(doc []byte, key string) ([]byte, bool, error) {
	invalid := errors.New("无法生成独立的上报探测配置")
	var config map[string]any
	if json.Unmarshal(doc, &config) != nil || key == "" {
		return nil, false, invalid
	}
	api, _ := config["api"].(map[string]any)
	sinks, _ := api["event_sinks"].([]any)
	var sink map[string]any
	for _, raw := range sinks {
		m, _ := raw.(map[string]any)
		if m["tag"] == "zboard" && m["type"] == "webhook" {
			sink = m
			break
		}
	}
	if sink == nil {
		return nil, false, invalid
	}
	u, err := url.Parse(stringField(sink, "url"))
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/api/zero/events") || u.Hostname() == "preview.invalid" {
		return nil, false, invalid
	}
	sink["headers"] = map[string]string{"authorization": "Bearer " + key, "x-zboard-event-probe": "1"}
	sink["events"] = []string{"engine.started"}
	target := stringField(sink, "detour")
	keep := map[string]bool{}
	groups, _ := config["outbound_groups"].([]any)
	byTag := map[string]map[string]any{}
	for _, raw := range groups {
		g := raw.(map[string]any)
		byTag[stringField(g, "tag")] = g
	}
	var include func(string)
	include = func(tag string) {
		if tag == "" || keep[tag] {
			return
		}
		keep[tag] = true
		g := byTag[tag]
		for _, field := range []string{"outbounds", "proxies"} {
			list, _ := g[field].([]any)
			for _, member := range list {
				child, _ := member.(string)
				include(child)
			}
		}
	}
	include(target)
	probe := map[string]any{
		"api":      map[string]any{"event_sinks": []any{sink}, "dispatcher": map[string]any{"webhook_timeout_ms": 5000, "max_retry_attempts": 1, "exhausted_delivery_policy": "dead_letter"}, "dead_letter_path": "probe.dead"},
		"inbounds": []any{BootstrapControlInbound()},
		"route":    map[string]any{"rules": []any{}, "final": map[string]any{"type": "direct"}},
	}
	for _, field := range []string{"outbounds", "outbound_groups"} {
		list, _ := config[field].([]any)
		filtered := []any{}
		for _, raw := range list {
			item := raw.(map[string]any)
			if keep[stringField(item, "tag")] {
				filtered = append(filtered, item)
			}
		}
		probe[field] = filtered
	}
	data, err := json.Marshal(probe)
	return data, u.Scheme == "https", err
}

type EventProbeResult struct {
	Path     string
	Fallback *bool
	Success  bool
	Stage    string
	Reason   string
}

func RunEventProbe(ctx context.Context, dialer KernelRemoteDialer, doc []byte) (EventProbeResult, error) {
	var result EventProbeResult
	unavailable := errors.New("节点探测未完成，请检查 SSH、Python 3 和 Zero 内核")
	session, err := dialer.Dial(ctx)
	if err != nil {
		return result, unavailable
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	runner, ok := session.(interface {
		RunWithInput(string, bool, string) (string, error)
	})
	if !ok {
		return result, unavailable
	}
	out, err := runner.RunWithInput("python3 -I -c '"+strings.ReplaceAll(eventProbeScript, "'", "'\\''")+"'", false, string(doc))
	var s eventSink
	if err != nil || json.Unmarshal([]byte(out), &s) != nil || s.Name != "zboard" || s.Egress == nil {
		return result, unavailable
	}
	result.Path = SafeEventTag(s.Egress.Actual)
	result.Fallback = s.Egress.Fallback
	result.Success = s.Success > 0
	if !result.Success {
		result.Reason, _ = eventFailure(s.Error)
		switch {
		case strings.Contains(s.Error, "HTTP "):
			result.Stage = "application"
		case strings.Contains(strings.ToLower(s.Error), "tls"), strings.Contains(strings.ToLower(s.Error), "certificat"):
			result.Stage = "tls"
		case result.Path == "":
			result.Stage = "connect"
		default:
			result.Stage = "unknown"
		}
	}
	return result, nil
}
