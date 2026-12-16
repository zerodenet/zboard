package zero

import (
	"strings"
	"testing"
)

func TestMaintenanceRepairRequiresMatchingHostEvidence(t *testing.T) {
	const request = `{"operation_id":"42","kind":"kernel_update"}`
	const receipt = `{"operation_id":"42","kind":"kernel_update","state":"rolled_back"}`
	if !ConfirmsHostRepair("42", request, receipt) {
		t.Fatal("matching repair rejected")
	}
	for _, bad := range []string{"", request, receipt + "{}", strings.Replace(receipt, "42", "43", 1), strings.Replace(receipt, "rolled_back", "succeeded", 1), strings.Replace(receipt, `"state":`, `"state":"rollback_failed","state":`, 1), strings.Replace(receipt, "kernel_update", "other", 1)} {
		if ConfirmsHostRepair("42", request, bad) {
			t.Fatalf("accepted %s", bad)
		}
	}
	if ConfirmsHostRepair("42", "", receipt) || ConfirmsHostRepair("44", request, receipt) {
		t.Fatal("missing or superseded request unlocked host")
	}
}
