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
		"cmd_install()",
		"cmd_maintain()",
		"cmd_rollback()",
		"apply_bbr_sysctl()",
		"zboard-zero-maintenance@.service",
		"ZBOARD_KERNEL_ACTIVATED=1",
		"ZBOARD_KERNEL_ROLLED_BACK=1",
		"rollback_failed",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("zero-node-manage.sh missing required marker %q", required)
		}
	}
	if !strings.Contains(MaintenanceSystemdUnit, "zboard-zero-manage maintain %i kernel_update") {
		t.Fatalf("unexpected MaintenanceSystemdUnit: %s", MaintenanceSystemdUnit)
	}
}
