package zero

const DeviceLoadEvent = "stats.device_load_sampled"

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
