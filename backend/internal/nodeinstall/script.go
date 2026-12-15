// Package nodeinstall embeds the unified, readable Linux/systemd Zero node
// installation, frozen maintenance.notify.v1 handoff executor, rollback, and
// BBR management script.
package nodeinstall

import _ "embed"

//go:embed zero-node-manage.sh
var Script []byte

// MaintenanceSystemdPathUnit uses systemd's native inotify path watcher (PID 1,
// zero extra resident agent/daemon) to wake the oneshot executor whenever Zero
// writes `/var/lib/zerodenet/maintenance/v1/request.json` or when a pending
// HTTPS report awaits retry.
const MaintenanceSystemdPathUnit = `[Unit]
Description=Watch Zero maintenance.notify.v1 handoff request

[Path]
PathChanged=/var/lib/zerodenet/maintenance/v1/request.json
PathExists=/var/lib/zerodenet/executor/pending-report.env
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=multi-user.target
`

// MaintenanceSystemdServiceUnit is the decoupled oneshot systemd unit executed
// outside zero.service's cgroup so stopping/restarting Zero never interrupts
// an in-flight kernel upgrade, rollback, or crash/reboot recovery.
const MaintenanceSystemdServiceUnit = `[Unit]
Description=ZBoard Zero maintenance.notify.v1 handoff executor
After=network-online.target
Wants=network-online.target
ConditionPathExists=|/var/lib/zerodenet/maintenance/v1/request.json
ConditionPathExists=|/var/lib/zerodenet/executor/pending-report.env

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage process-handoff

[Install]
WantedBy=multi-user.target
`
