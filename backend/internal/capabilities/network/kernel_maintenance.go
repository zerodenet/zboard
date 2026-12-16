package network

import (
	"encoding/hex"
	"errors"
	"strings"
)

// KernelMaintenanceResult contains host observations, never desired values.
type KernelMaintenanceResult struct {
	Status              string
	Message             string
	Error               string
	InstalledVersion    string
	InstalledSHA256     string
	AppliedConfigSHA256 string
	PlatformOS          string
	Architecture        string
	Libc                string
}

// CheckActivation rechecks the immutable operation target when committing a
// success. A stale verifier must not publish evidence against a changed target.
func (r KernelMaintenanceResult) CheckActivation(version, digest string, live KernelProbe) error {
	normalize := func(v string) string { return strings.TrimPrefix(strings.TrimSpace(v), "v") }
	if !live.Installed || normalize(live.Version) == "" || normalize(live.Version) != normalize(r.InstalledVersion) || (version != "" && normalize(version) != normalize(live.Version)) {
		return errors.New("running version does not match maintenance evidence")
	}
	raw, err := hex.DecodeString(live.BinarySHA256)
	if err != nil || len(raw) != 32 || !strings.EqualFold(live.BinarySHA256, r.InstalledSHA256) || (digest != "" && !strings.EqualFold(live.BinarySHA256, digest)) {
		return errors.New("running binary does not match maintenance evidence")
	}
	return nil
}
