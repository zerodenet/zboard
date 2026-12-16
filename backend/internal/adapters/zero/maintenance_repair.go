package zero

import (
	"encoding/json"
	"io"
	"strings"
)

// ConfirmsHostRepair requires the original request and a matching positive
// receipt. A missing slot or a different terminal operation proves nothing.
func ConfirmsHostRepair(id, request, receipt string) bool {
	if _, err := ParseCanonicalMaintenanceOperationIDUint64(id); err != nil {
		return false
	}
	return matchesHandoff(request, map[string]string{"operation_id": id, "kind": MaintenanceKindKernelUpdate}) &&
		matchesHandoff(receipt, map[string]string{"operation_id": id, "kind": MaintenanceKindKernelUpdate, "state": string(MaintenanceStatusRolledBack)})
}

// Consume each expected field once. Unmarshalling directly into a struct
// would accept duplicate keys, including contradictory states.
func matchesHandoff(raw string, expected map[string]string) bool {
	if len(raw) > MaintenanceMaxHandoffFileBytes {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return false
		}
		want, found := expected[key]
		var actual string
		if !found || dec.Decode(&actual) != nil || actual != want {
			return false
		}
		delete(expected, key)
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || len(expected) != 0 {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}
