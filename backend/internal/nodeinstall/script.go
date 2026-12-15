// Package nodeinstall embeds the unified, readable Linux/systemd Zero node
// installation, maintenance, rollback, and BBR management script.
package nodeinstall

import _ "embed"

//go:embed zero-node-manage.sh
var Script []byte

// MaintenanceSystemdPathUnit uses systemd's native inotify path watcher (PID 1,
// zero extra resident agent/daemon) to trigger the decoupled oneshot executor
// whenever Zero writes a durable request file under
// `/var/lib/zerodenet/maintenance/requests/<operation_id>.json`.
const MaintenanceSystemdPathUnit = `[Unit]
Description=Watch Zero maintenance handoff requests

[Path]
DirectoryNotEmpty=/var/lib/zerodenet/maintenance/requests
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=multi-user.target
`

// MaintenanceSystemdServiceUnit is the decoupled oneshot systemd unit executed
// outside zero.service's cgroup so stopping/restarting Zero never interrupts
// an in-flight kernel upgrade or automatic rollback.
const MaintenanceSystemdServiceUnit = `[Unit]
Description=ZBoard Zero maintenance handoff executor
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage process-handoff
`
