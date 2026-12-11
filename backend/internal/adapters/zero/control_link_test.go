package zero

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

type noopTestCipher struct{}

func (noopTestCipher) Encrypt(value string) (string, error) { return value, nil }
func (noopTestCipher) Decrypt(value string) (string, error) { return value, nil }

func TestControlLinkURLConversion(t *testing.T) {
	wsURL, insecure, err := ControlLinkURL("https://panel.example.com/")
	if err != nil || wsURL != "wss://panel.example.com/api/zero/control/ws" || insecure {
		t.Fatalf("https conversion: url=%q insecure=%t err=%v", wsURL, insecure, err)
	}
	wsURL, insecure, err = ControlLinkURL("http://192.168.50.20:18080/sub/")
	if err != nil || wsURL != "ws://192.168.50.20:18080/sub/api/zero/control/ws" || !insecure {
		t.Fatalf("http conversion: url=%q insecure=%t err=%v", wsURL, insecure, err)
	}
	if _, _, err := ControlLinkURL("ftp://bad.example"); err == nil {
		t.Fatal("expected unsupported scheme error")
	}
}

func TestRuntimeConfigurationRendersControlConnectOnlyWhenEnabled(t *testing.T) {
	renderer := RuntimeConfigurationRenderer{Cipher: noopTestCipher{}}
	baseReq := RuntimeConfigurationRenderRequest{
		NodeID: 7,
		APIKey: "secret-key",
		Now:    time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC),
		Snapshot: network.RuntimeConfigurationSnapshot{
			SiteURL: "http://192.168.50.20:18080",
		},
	}

	rawWithout, _, err := renderer.Render(baseReq)
	if err != nil {
		t.Fatalf("render without control link: %v", err)
	}
	var docWithout map[string]any
	if err := json.Unmarshal(rawWithout, &docWithout); err != nil {
		t.Fatal(err)
	}
	apiWithout := docWithout["api"].(map[string]any)
	if _, exists := apiWithout["control"]; exists {
		t.Fatalf("historical kernel config must omit api.control when ControlLink=false: %s", rawWithout)
	}

	withReq := baseReq
	withReq.ControlLink = true
	rawWith, _, err := renderer.Render(withReq)
	if err != nil {
		t.Fatalf("render with control link: %v", err)
	}
	var docWith struct {
		API struct {
			Control struct {
				Connect struct {
					URLs          []string `json:"urls"`
					APIKey        string   `json:"api_key"`
					SourceID      string   `json:"source_id"`
					AllowInsecure bool     `json:"allow_insecure"`
				} `json:"connect"`
			} `json:"control"`
		} `json:"api"`
	}
	if err := json.Unmarshal(rawWith, &docWith); err != nil {
		t.Fatal(err)
	}
	connect := docWith.API.Control.Connect
	if len(connect.URLs) != 1 || connect.URLs[0] != "ws://192.168.50.20:18080/api/zero/control/ws" || connect.APIKey != "secret-key" || connect.SourceID != "node-7" || !connect.AllowInsecure {
		t.Fatalf("unexpected api.control.connect: %+v", connect)
	}
}

func TestFrameControlClientApplyAndPartialCommitOutcomes(t *testing.T) {
	t.Run("retirement unconfirmed is treated as committed", func(t *testing.T) {
		client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{
				"api_id":  "zero.api.v2",
				"version": "0.1.0",
				"id":      req["id"],
				"ok":      false,
				"error": map[string]any{
					"code":    "internal",
					"message": "configuration committed; endpoint business termination was not confirmed; query current state",
				},
			})
		})
		res, err := client.ApplyConfigContext(context.Background(), []byte(`{"inbounds":[]}`))
		if err != nil || !res.Committed || !res.RetirementUnconfirmed || res.MayHaveApplied {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("validation rejection is unapplied", func(t *testing.T) {
		client := NewFrameControlClient(func(ctx context.Context, req map[string]any) ([]byte, error) {
			return json.Marshal(map[string]any{
				"api_id": "zero.api.v2",
				"id":     req["id"],
				"ok":     false,
				"error": map[string]any{
					"code":    "invalid_argument",
					"message": "unknown field `dial`",
				},
			})
		})
		res, err := client.ApplyConfigContext(context.Background(), []byte(`{"inbounds":[]}`))
		var cmdErr *ControlCommandError
		if err == nil || !errors.As(err, &cmdErr) || res.Committed || res.MayHaveApplied || !strings.Contains(cmdErr.Message, "unknown field") {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}
