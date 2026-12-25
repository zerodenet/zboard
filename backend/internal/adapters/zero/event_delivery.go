package zero

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Only project allowlisted fields. Never return the raw Sinks response or driver errors.
type EventDelivery struct {
	SampledAt    *time.Time `json:"sampled_at,omitempty"`
	Unknown      bool       `json:"unknown"`
	LastSuccess  *time.Time `json:"last_success_at,omitempty"`
	Duration     *uint64    `json:"duration_ms,omitempty"`
	ActualEgress string     `json:"actual_egress,omitempty"`
	Fallback     *bool      `json:"fallback_active,omitempty"`
	Count        *uint64    `json:"unacked_count,omitempty"`
	OldestMS     *int64     `json:"oldest_age_ms,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Suggestion   string     `json:"suggestion,omitempty"`
}

type eventSink struct {
	Name     string
	Success  int64   `json:"last_success_at_unix_ms"`
	Failure  int64   `json:"last_failure_at_unix_ms"`
	Error    string  `json:"last_error"`
	Duration *uint64 `json:"last_delivery_duration_ms"`
	Backlog  *struct {
		Count  *uint64 `json:"unacked_count"`
		Oldest int64   `json:"oldest_unacked_at_unix_ms"`
		Sample int64   `json:"sampled_at_unix_ms"`
	} `json:"backlog"`
	Egress *struct {
		Actual   string `json:"actual_egress"`
		Fallback *bool  `json:"fallback_active"`
	} `json:"egress"`
}

var safeEventTag = regexp.MustCompile(`^([\p{L}\p{N}_.()+ -]+/)?[\p{L}\p{N}_.()+ -]+$`)

func SafeEventTag(tag string) string {
	if tag == "" {
		return ""
	}
	if len(tag) > 160 || !safeEventTag.MatchString(tag) || strings.Contains(strings.ToLower(tag), "bearer ") {
		return "已隐藏"
	}
	return tag
}

func eventFailure(raw string) (string, string) {
	msg := strings.ToLower(raw)
	switch {
	case strings.Contains(msg, "http 401"), strings.Contains(msg, "http 403"):
		return "接收端拒绝认证", "检查节点凭据和接收端授权"
	case strings.Contains(msg, "http "):
		return "接收端响应异常", "检查事件接口和接收端负载"
	case strings.Contains(msg, "tls"), strings.Contains(msg, "certificat"):
		return "TLS 握手失败", "核对证书、域名和节点时间"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"):
		return "投递超时", "测试出口延迟并检查接收端负载"
	case strings.Contains(msg, "connect"), strings.Contains(msg, "dial"), strings.Contains(msg, "detour"):
		return "出口建连失败", "检查代理池可用性并测试上报出口"
	default:
		return "投递失败", "测试上报路径并核对接收端和死信记录"
	}
}

func (c *ControlClient) EventDelivery(ctx context.Context) (EventDelivery, error) {
	var snapshot struct{ Sinks []eventSink }
	if err := c.QueryContext(ctx, "sinks", struct{}{}, &snapshot); err != nil {
		return EventDelivery{}, err
	}
	for _, s := range snapshot.Sinks {
		if s.Name != "zboard" {
			continue
		}
		if s.Egress == nil && s.Backlog == nil {
			return EventDelivery{}, ErrControlEvidence
		}
		d := EventDelivery{Duration: s.Duration}
		if s.Success > 0 {
			t := time.UnixMilli(s.Success).UTC()
			d.LastSuccess = &t
		}
		if s.Egress != nil {
			d.ActualEgress = SafeEventTag(s.Egress.Actual)
			d.Fallback = s.Egress.Fallback
		}
		if b := s.Backlog; b != nil && b.Sample > 0 {
			t := time.UnixMilli(b.Sample).UTC()
			d.SampledAt = &t
			d.Count = b.Count
			if b.Count != nil && *b.Count > 0 && b.Oldest > 0 && b.Oldest <= b.Sample {
				age := b.Sample - b.Oldest
				d.OldestMS = &age
			}
		} else if s.Backlog == nil {
			// The live query timestamps the other observations only. Queue data stays unknown.
			t := time.Now().UTC()
			d.SampledAt = &t
		}
		switch {
		case s.Error != "" && (s.Failure == 0 || s.Failure >= s.Success):
			d.Reason, d.Suggestion = eventFailure(s.Error)
		case d.Fallback != nil && *d.Fallback:
			d.Reason = "已回退直连"
			d.Suggestion = "检查代理建连并确认恢复后切回"
		case d.Count == nil:
			d.Suggestion = "积压未知，请检查持久队列后刷新"
		case *d.Count > 0:
			d.Suggestion = "对照新增和确认速率，检查接收端、重试与死信"
		}
		return d, nil
	}
	return EventDelivery{}, ErrControlEvidence
}
