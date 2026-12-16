// Package nodeinstall embeds the unified, readable Linux/systemd Zero node
// installation, frozen maintenance.notify.v1 handoff executor, rollback, and
// BBR management script.
package nodeinstall

import _ "embed"

//go:embed zero-node-manage.sh
var Script []byte

// ManageScriptVersion is the semantic version of the embedded zboard-zero-manage script.
const ManageScriptVersion = "1.2.0"

// MaintenanceSystemdPathUnit uses systemd's native edge-triggered inotify path
// watcher (PID 1, zero extra resident agent/daemon) to wake the oneshot executor
// whenever Zero atomically writes `/var/lib/zerodenet/maintenance/v1/request.json`.
// Pending report retries are handled by MaintenanceSystemdTimerUnit (bounded
// cadence) rather than level-triggered PathExists to prevent tight retry loops.
const MaintenanceSystemdPathUnit = `[Unit]
Description=Watch Zero maintenance.notify.v1 handoff request

[Path]
PathChanged=/var/lib/zerodenet/maintenance/v1/request.json
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=multi-user.target
`

// MaintenanceSystemdTimerUnit provides bounded periodic retries for undelivered
// pending HTTPS reports and interrupted maintenance recovery without tight loops
// or any resident agent process.
const MaintenanceSystemdTimerUnit = `[Unit]
Description=Periodic retry for pending ZBoard Zero maintenance reports and recovery

[Timer]
OnBootSec=30s
OnUnitActiveSec=60s
AccuracySec=10s
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=timers.target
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
