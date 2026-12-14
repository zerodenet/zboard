package zero

import (
	"context"
	"errors"
	"strings"
)

const DeviceLoadEvent = "stats.device_load_sampled"

// DeviceLoadProbeConfig is a minimal temporary document used to probe whether a
// Zero kernel accepts the `stats.device_load_sampled` event type via
// `config.validate` (over the reverse control link) or `zero validate` (SSH).
var DeviceLoadProbeConfig = []byte(`{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"api":{"event_sinks":[{"tag":"probe","type":"webhook","url":"https://example.invalid","events":["stats.device_load_sampled"]}]}}`)

// ProbeDeviceLoadWithClient checks whether a live Zero kernel supports
// `stats.device_load_sampled` over its native control API (`config.validate`)
// without dialing SSH. Returns (supported, known).
func ProbeDeviceLoadWithClient(ctx context.Context, client *ControlClient) (bool, bool) {
	if client == nil {
		return false, false
	}
	err := client.ValidateConfigContext(ctx, DeviceLoadProbeConfig)
	if err == nil {
		return true, true
	}
	var cmdErr *ControlCommandError
	if errors.As(err, &cmdErr) {
		msg := strings.ToLower(cmdErr.Message)
		if strings.Contains(msg, "unknown event type") || strings.Contains(msg, "device_load_sampled") {
			return false, true
		}
	}
	return false, false
}

// Validate the event with the installed binary. Older builds reject unknown
// event types, and build-info does not advertise runtime query capabilities.
// This only validates a temporary document; it opens no listener or webhook.
const DeviceLoadProbe = `
test -n "$load_binary" || exit 0
load_probe=$(mktemp "${TMPDIR:-/tmp}/zboard-load.XXXXXXXX") || exit 0
trap 'rm -f "$load_probe"' EXIT
cat > "$load_probe" <<'ZBOARD_DEVICE_LOAD'
{"inbounds":[{"tag":"probe","listen":{"address":"127.0.0.1","port":0},"protocol":{"type":"direct"}}],"outbounds":[],"route":{"final":{"type":"direct"},"rules":[]},"api":{"event_sinks":[{"tag":"probe","type":"webhook","url":"https://example.invalid","events":["stats.device_load_sampled"]}]}}
ZBOARD_DEVICE_LOAD
if load_result=$("$load_binary" validate "$load_probe" 2>&1); then
  printf 'ZBOARD_DEVICE_LOAD=1\n'
else
  case "$load_result" in
    *"unknown event type "*stats.device_load_sampled*) printf 'ZBOARD_DEVICE_LOAD=0\n' ;;
  esac
fi
`
