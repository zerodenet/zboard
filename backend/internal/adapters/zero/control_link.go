package zero

import (
	"fmt"
	"net/url"
	"strings"
)

const ControlLinkWSPath = "/api/zero/control/ws"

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
    else
      case "$link_result" in
        *"unknown field"*connect*|*"requires Cargo feature"*connector*) printf 'ZBOARD_CONTROL_LINK=0\n' ;;
      esac
    fi
    rm -f "$link_probe"
  fi
fi
`
