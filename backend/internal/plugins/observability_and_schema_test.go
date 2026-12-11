package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	pluginv1 "github.com/zerodenet/zboard/backend/pkg/pluginapi/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeControlClient struct {
	pluginv1.PluginControlClient
	validateFn func(context.Context, *pluginv1.ConfigRequest) (*pluginv1.ConfigResult, error)
	applyFn    func(context.Context, *pluginv1.ConfigRequest) (*pluginv1.HealthResult, error)
}

func (f fakeControlClient) ValidateConfig(ctx context.Context, in *pluginv1.ConfigRequest, _ ...grpc.CallOption) (*pluginv1.ConfigResult, error) {
	return f.validateFn(ctx, in)
}

func (f fakeControlClient) ApplyConfig(ctx context.Context, in *pluginv1.ConfigRequest, _ ...grpc.CallOption) (*pluginv1.HealthResult, error) {
	return f.applyFn(ctx, in)
}

func TestPluginLogBufferBoundingAndRedaction(t *testing.T) {
	buf := &pluginLogBuffer{}
	w := newPluginLogWriter(buf, "stderr")
	_, _ = w.Write([]byte("booting with Authorization: Bearer supersecretvalue123456\n"))
	_, _ = w.Write([]byte("connecting api_key=sk_live_9876543210 password:mysecretpass\n"))
	_, _ = w.Write([]byte("partial line without newline"))
	w.Flush()

	entries, truncated := buf.snapshot()
	if truncated {
		t.Fatalf("expected truncated=false for 3 entries")
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 log entries, got %d", len(entries))
	}
	if strings.Contains(entries[0].Message, "supersecretvalue123456") || !strings.Contains(entries[0].Message, "[REDACTED]") {
		t.Fatalf("expected bearer token redaction, got %q", entries[0].Message)
	}
	if strings.Contains(entries[1].Message, "sk_live_9876543210") || strings.Contains(entries[1].Message, "mysecretpass") {
		t.Fatalf("expected secret key/value redaction, got %q", entries[1].Message)
	}
	if entries[2].Message != "partial line without newline" {
		t.Fatalf("expected flushed partial line, got %q", entries[2].Message)
	}

	for i := 0; i < maxPluginLogEntries+25; i++ {
		buf.append("stdout", fmt.Sprintf("line-%d", i))
	}
	entries, truncated = buf.snapshot()
	if !truncated {
		t.Fatalf("expected truncated=true after exceeding ring limit")
	}
	if len(entries) != maxPluginLogEntries {
		t.Fatalf("expected %d entries, got %d", maxPluginLogEntries, len(entries))
	}
	if entries[len(entries)-1].Message != fmt.Sprintf("line-%d", maxPluginLogEntries+24) {
		t.Fatalf("expected newest entry preserved, got %q", entries[len(entries)-1].Message)
	}
}

func TestProcessApplySurfacesSanitizedConfigErrors(t *testing.T) {
	proc := &process{
		api: fakeControlClient{
			validateFn: func(context.Context, *pluginv1.ConfigRequest) (*pluginv1.ConfigResult, error) {
				return nil, status.Error(codes.InvalidArgument, "webhook_url must use https (token=secret_12345)")
			},
		},
	}
	_, err := proc.apply(context.Background(), []byte(`{}`), 1)
	if err == nil {
		t.Fatalf("expected validation error")
	}
	if !strings.Contains(err.Error(), "plugin rejected configuration") {
		t.Fatalf("expected stable prefix, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "webhook_url must use https") {
		t.Fatalf("expected actionable plugin reason, got %q", err.Error())
	}
	if strings.Contains(err.Error(), "secret_12345") {
		t.Fatalf("expected secret redaction in error detail, got %q", err.Error())
	}

	procApplyFail := &process{
		api: fakeControlClient{
			validateFn: func(context.Context, *pluginv1.ConfigRequest) (*pluginv1.ConfigResult, error) {
				return &pluginv1.ConfigResult{NormalizedJson: []byte(`{"ok":true}`)}, nil
			},
			applyFn: func(context.Context, *pluginv1.ConfigRequest) (*pluginv1.HealthResult, error) {
				return &pluginv1.HealthResult{Healthy: false, Message: "upstream endpoint unreachable"}, nil
			},
		},
	}
	_, err = procApplyFail.apply(context.Background(), []byte(`{"ok":true}`), 2)
	if err == nil || !strings.Contains(err.Error(), "plugin could not apply configuration: upstream endpoint unreachable") {
		t.Fatalf("expected health message surfaced, got %v", err)
	}
}

func TestManifestOptionalConfigSchemaBackwardsCompatible(t *testing.T) {
	base := func(schema json.RawMessage) Manifest {
		m := Manifest{
			SchemaVersion: 1,
			ID:            "example.schema-test",
			Name:          "Schema Test",
			Version:       "1.0.0",
			Requires:      Requirements{Protocol: 1, Bridge: 1},
			Capabilities:  []string{PageCapability, ConfigCapability},
			Surfaces:      []string{"admin"},
			Components: Components{
				UI: map[string]string{"admin": "ui/index.html"},
			},
			ConfigSchema: schema,
			Files: map[string]string{
				"ui/index.html": strings.Repeat("a", 64),
			},
		}
		m.Contributions.Pages = []Page{{ID: "home", Surface: "admin", Title: "Home"}}
		return m
	}

	// Omitted config_schema remains valid for existing plugins.
	if err := base(nil).Validate(); err != nil {
		t.Fatalf("expected manifest without config_schema to stay valid: %v", err)
	}

	// Valid config_schema passes validation and DecodeStrict.
	validSchema := json.RawMessage(`{
		"type": "object",
		"required": ["endpoint"],
		"properties": {
			"endpoint": {"type": "string", "title": "API Endpoint", "format": "url"},
			"secret": {"type": "string", "title": "API Key", "format": "password"},
			"retries": {"type": "integer", "default": 3},
			"enabled": {"type": "boolean", "default": true}
		}
	}`)
	m := base(validSchema)
	if err := m.Validate(); err != nil {
		t.Fatalf("expected valid config_schema to pass: %v", err)
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	var decoded Manifest
	if err := DecodeStrict(encoded, &decoded); err != nil {
		t.Fatalf("DecodeStrict failed on manifest with config_schema: %v", err)
	}

	// Invalid property type is rejected.
	invalidSchema := json.RawMessage(`{"type":"object","properties":{"bad":{"type":"array"}}}`)
	if err := base(invalidSchema).Validate(); err == nil {
		t.Fatalf("expected unsupported property type to fail validation")
	}

	// Required referencing missing property is rejected.
	missingReq := json.RawMessage(`{"type":"object","required":["missing"],"properties":{"ok":{"type":"string"}}}`)
	if err := base(missingReq).Validate(); err == nil {
		t.Fatalf("expected missing required field to fail validation")
	}
}

func TestSessionLockDoesNotBlockOnLifecycleMutex(t *testing.T) {
	m := &Manager{
		processes:         map[string]*process{},
		logs:              map[string]*pluginLogBuffer{},
		sessions:          map[string]Session{},
		capabilityWindows: map[string]capabilityAdmissionWindow{},
	}
	// Hold lifecycle mutex (simulating slow plugin process start/reload)
	m.mu.Lock()
	defer m.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("plugin:test:%d", idx)
			if err := m.admitPluginCall(key, 5); err != nil {
				t.Errorf("admitPluginCall failed: %v", err)
			}
			m.RevokeSession("non-existent", 1)
			m.recordLog("example.test", "stdout", fmt.Sprintf("msg-%d", idx))
		}(i)
	}
	wg.Wait()

	if err := m.admitPluginCall("plugin:limit", 1); err != nil {
		t.Fatalf("first call should succeed: %v", err)
	}
	if err := m.admitPluginCall("plugin:limit", 1); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second call should rate limit, got %v", err)
	}
}
