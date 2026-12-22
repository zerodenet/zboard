package zero

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const ControlLinkWSPath = "/api/zero/control/ws"

// ControlLinkExtendedProbeConfig is a minimal temporary document used to probe
// whether a Zero kernel supports the extended `api.control.connect` fields
// (`connect_timeout_ms`, `announce_health_on_connect`, `auto_subscribe_events`)
// via `config.validate` without SSH.
var ControlLinkExtendedProbeConfig = []byte(`{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"api":{"control":{"connect":{"urls":["wss://example.invalid/api/zero/control/ws"],"api_key":"probe","source_id":"node-0","connect_timeout_ms":15000,"announce_health_on_connect":true,"auto_subscribe_events":["config.changed"]}}}}`)

// ControlLinkDetourProbeConfig is a minimal temporary document used to probe
// whether a Zero kernel supports `api.control.connect.detour` referencing a
// configured outbound without touching business routing rules.
var ControlLinkDetourProbeConfig = []byte(`{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[{"tag":"mgmt-probe","protocol":{"type":"direct"}}],"route":{"final":{"type":"direct"},"rules":[]},"api":{"control":{"connect":{"urls":["wss://example.invalid/api/zero/control/ws"],"api_key":"probe","source_id":"node-0","detour":"mgmt-probe"}}}}`)

// ProbeControlLinkExtendedWithClient checks whether a live Zero kernel accepts
// the extended `api.control.connect` schema over its native control API.
func ProbeControlLinkExtendedWithClient(ctx context.Context, client *ControlClient) (bool, bool) {
	return probeControlLinkSchemaWithClient(ctx, client, ControlLinkExtendedProbeConfig)
}

// ProbeControlLinkDetourWithClient checks whether a live Zero kernel accepts
// `api.control.connect.detour` over its native control API.
func ProbeControlLinkDetourWithClient(ctx context.Context, client *ControlClient) (bool, bool) {
	return probeControlLinkSchemaWithClient(ctx, client, ControlLinkDetourProbeConfig)
}

func probeControlLinkSchemaWithClient(ctx context.Context, client *ControlClient, doc []byte) (bool, bool) {
	if client == nil {
		return false, false
	}
	err := client.ValidateConfigContext(ctx, doc)
	if err == nil {
		return true, true
	}
	var cmdErr *ControlCommandError
	if errors.As(err, &cmdErr) {
		msg := strings.ToLower(cmdErr.Message)
		if strings.Contains(msg, "unknown field") || strings.Contains(msg, "invalid_argument") || strings.Contains(msg, "validation") {
			return false, true
		}
	}
	return false, false
}

// ControlLinkURL converts ZBoard's configured HTTP(S) site_url into Zero's
// outbound reverse control-link WebSocket URL (`wss://` or `ws://`) and
// reports whether `allow_insecure: true` is required by Zero's validator.
func ControlLinkURL(panelURL string) (string, bool, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(panelURL), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", false, fmt.Errorf("invalid panel URL for Zero control link")
	}
	var scheme string
	allowInsecure := false
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		scheme = "wss"
	case "http":
		scheme = "ws"
		allowInsecure = true
	default:
		return "", false, fmt.Errorf("unsupported panel URL scheme %q for Zero control link", parsed.Scheme)
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	return fmt.Sprintf("%s://%s%s%s", scheme, parsed.Host, basePath, ControlLinkWSPath), allowInsecure, nil
}

// ControlLinkProbe validates a minimal temporary document containing
// `api.control.connect` with the node's running Zero binary. Historical Zero
// builds reject the unknown `connect` field under `deny_unknown_fields`, so
// ZBoard only emits `api.control.connect` when the installed binary confirms
// support. Runs after DeviceLoadProbe so `$load_binary` is already resolved.
const ControlLinkProbe = `
if [ -n "$load_binary" ]; then
  link_probe=$(mktemp "${TMPDIR:-/tmp}/zboard-link.XXXXXXXX") || link_probe=""
  if [ -n "$link_probe" ]; then
    cat > "$link_probe" <<'ZBOARD_CONTROL_LINK'
{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"api":{"control":{"connect":{"urls":["wss://example.invalid/api/zero/control/ws"],"api_key":"probe","source_id":"node-0"}}}}
ZBOARD_CONTROL_LINK
    if link_result=$("$load_binary" validate "$link_probe" 2>&1); then
      printf 'ZBOARD_CONTROL_LINK=1\n'
      cat > "$link_probe" <<'ZBOARD_CONTROL_LINK_EXT'
{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"api":{"control":{"connect":{"urls":["wss://example.invalid/api/zero/control/ws"],"api_key":"probe","source_id":"node-0","connect_timeout_ms":15000,"announce_health_on_connect":true,"auto_subscribe_events":["config.changed"]}}}}
ZBOARD_CONTROL_LINK_EXT
      if "$load_binary" validate "$link_probe" >/dev/null 2>&1; then
        printf 'ZBOARD_CONTROL_LINK_EXTENDED=1\n'
      else
        printf 'ZBOARD_CONTROL_LINK_EXTENDED=0\n'
      fi
      cat > "$link_probe" <<'ZBOARD_CONTROL_LINK_DETOUR'
{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[{"tag":"mgmt-probe","protocol":{"type":"direct"}}],"route":{"final":{"type":"direct"},"rules":[]},"api":{"control":{"connect":{"urls":["wss://example.invalid/api/zero/control/ws"],"api_key":"probe","source_id":"node-0","detour":"mgmt-probe"}}}}
ZBOARD_CONTROL_LINK_DETOUR
      if "$load_binary" validate "$link_probe" >/dev/null 2>&1; then
        printf 'ZBOARD_CONTROL_LINK_DETOUR=1\n'
      else
        printf 'ZBOARD_CONTROL_LINK_DETOUR=0\n'
      fi
    else
      case "$link_result" in
        *"unknown field"*connect*|*"requires Cargo feature"*connector*) printf 'ZBOARD_CONTROL_LINK=0\n' ;;
      esac
    fi
    rm -f "$link_probe"
  fi
fi
`
