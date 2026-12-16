package nodeinstall

import (
	"bytes"
	"strings"
	"testing"
)

func TestEmbeddedManageScriptIntegrity(t *testing.T) {
	if len(Script) == 0 {
		t.Fatal("embedded zero-node-manage.sh must not be empty")
	}
	if bytes.Contains(Script, []byte("\r\n")) {
		t.Fatal("zero-node-manage.sh must use LF line endings, not CRLF")
	}
	text := string(Script)
	for _, required := range []string{
		"#!/bin/sh",
		"ZBOARD_MANAGE_SCRIPT_VERSION=",
		"cmd_install()",
		"cmd_process_handoff()",
		"cmd_maintain()",
		"cmd_flush_reports()",
		"cmd_rollback()",
		"cmd_repair_confirm()",
		"cmd_start()",
		"cmd_stop()",
		"cmd_restart()",
		"cmd_uninstall()",
		"cmd_version()",
		"apply_bbr_sysctl()",
		"validate_manage_script()",
		"acquire_handoff_lock()",
		"release_handoff_lock()",
		"flock -u",
		"/var/lib/zerodenet/maintenance/v1",
		"handoff.lock",
		"request.json",
		"receipt.json",
		"binding.json",
		"pending-report.env",
		"rejected-report-",
		"write_stage_record()",
		"recover_local_stage_unlocked()",
		"validate_handoff_for_op_locked()",
		"finalize_maintenance_terminal_state()",
		"rolling_back",
		"--maintenance-dir",
		"zboard-zero-maintenance.path",
		"zboard-zero-maintenance.service",
		"zboard-zero-maintenance.timer",
		"ZBOARD_KERNEL_ACTIVATED=1",
		"ZBOARD_KERNEL_ROLLED_BACK=1",
		"ZBOARD_REPAIR_CONFIRMED=1",
		"rollback_failed",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("zero-node-manage.sh missing required marker %q", required)
		}
	}
	if !strings.Contains(MaintenanceSystemdPathUnit, "PathChanged=/var/lib/zerodenet/maintenance/v1/request.json") {
		t.Fatalf("unexpected MaintenanceSystemdPathUnit: %s", MaintenanceSystemdPathUnit)
	}
	if strings.Contains(MaintenanceSystemdPathUnit, "PathExists=") {
		t.Fatalf("MaintenanceSystemdPathUnit must NOT use level-triggered PathExists (use bounded timer): %s", MaintenanceSystemdPathUnit)
	}
	if !strings.Contains(MaintenanceSystemdTimerUnit, "OnUnitActiveSec=60s") {
		t.Fatalf("unexpected MaintenanceSystemdTimerUnit: %s", MaintenanceSystemdTimerUnit)
	}
	if !strings.Contains(MaintenanceSystemdServiceUnit, "zboard-zero-manage process-handoff") {
		t.Fatalf("unexpected MaintenanceSystemdServiceUnit: %s", MaintenanceSystemdServiceUnit)
	}
}
