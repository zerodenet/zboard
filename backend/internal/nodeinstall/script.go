// Package nodeinstall embeds the unified, readable Linux/systemd Zero node
// installation, maintenance, rollback, and BBR management script.
package nodeinstall

import _ "embed"

//go:embed zero-node-manage.sh
var Script []byte

// MaintenanceSystemdUnit is the decoupled oneshot systemd unit triggered by
// Zero's maintenance.notify handler (or systemd-run) so upgrading/restarting
// zero.service never terminates the in-flight maintenance executor.
const MaintenanceSystemdUnit = `[Unit]
Description=ZBoard Zero maintenance task %i
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage maintain %i kernel_update
`
