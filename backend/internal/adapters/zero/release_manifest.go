package zero

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

const (
	ReleaseManifestFilename          = "release-manifest.json"
	ReleaseManifestSignatureFilename = "release-manifest.json.minisig"
	ReleaseManifestSchemaVersionV1   = 1

	TrustSourceMinisignManifestV1     = "minisign_manifest_v1"
	TrustSourceManifestV1Unverified   = "manifest_v1_unverified_publisher"
	TrustSourceLegacySHA256           = "legacy_sha256_unverified_publisher"
	TrustSourceOfflineUpload          = "offline_operator_upload"
)

var (
	lowercaseHexSHA256Pattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	lowercaseHexCommitPattern = regexp.MustCompile(`^[a-f0-9]{40,64}$`)
)

// ReleaseManifestV1 models the immutable Zero release manifest contract (`schema_version = 1`).
// Extra forward-compatible fields are ignored cleanly during unmarshaling.
type ReleaseManifestV1 struct {
	SchemaVersion int                 `json:"schema_version"`
	Product       string              `json:"product"`
	Version       string              `json:"version"`
	GitCommit     string              `json:"git_commit"`
	Artifacts     []ReleaseArtifactV1 `json:"artifacts"`
}

// ReleaseArtifactV1 describes one immutable, verifiable release archive and its
// extracted executable binary inside ReleaseManifestV1.
type ReleaseArtifactV1 struct {
	Name         string   `json:"name"`
	OS           string   `json:"os"`
	Arch         string   `json:"arch"`
	ABI          string   `json:"abi"`
	Features     []string `json:"features,omitempty"`
	SHA256       string   `json:"sha256"`
	BinaryName   string   `json:"binary_name"`
	BinarySHA256 string   `json:"binary_sha256"`
}

// VerifyAndParseReleaseManifestV1 cryptographically verifies `rawManifest`
// against `rawMinisig` using the independently pinned `trustedPubKeyText`
// BEFORE parsing and validating the manifest JSON.
//
// Security invariant: verification failure NEVER silently falls back.
func VerifyAndParseReleaseManifestV1(rawManifest, rawMinisig []byte, trustedPubKeyText string) (ReleaseManifestV1, error) {
	if strings.TrimSpace(trustedPubKeyText) == "" {
		return ReleaseManifestV1{}, errors.New("trusted Zero release Minisign public key is not configured")
	}
	if len(rawManifest) == 0 {
		return ReleaseManifestV1{}, errors.New("release-manifest.json is empty")
	}
	if len(rawMinisig) == 0 {
		return ReleaseManifestV1{}, errors.New("release-manifest.json.minisig is empty")
	}
	if _, err := VerifyMinisign(trustedPubKeyText, rawManifest, rawMinisig); err != nil {
		return ReleaseManifestV1{}, fmt.Errorf("release-manifest.json signature verification failed: %w", err)
	}
	return ParseAndValidateReleaseManifestV1(rawManifest)
}

// ParseAndValidateReleaseManifestV1 parses and strictly validates the schema of
// `release-manifest.json` v1 while tolerating forward-compatible extra fields.
func ParseAndValidateReleaseManifestV1(rawManifest []byte) (ReleaseManifestV1, error) {
	var manifest ReleaseManifestV1
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return ReleaseManifestV1{}, fmt.Errorf("parse release-manifest.json: %w", err)
	}
	if manifest.SchemaVersion != ReleaseManifestSchemaVersionV1 {
		return ReleaseManifestV1{}, fmt.Errorf("unsupported release-manifest schema_version %d (expected %d)", manifest.SchemaVersion, ReleaseManifestSchemaVersionV1)
	}
	if strings.TrimSpace(manifest.Product) != "zero" {
		return ReleaseManifestV1{}, fmt.Errorf("unexpected release-manifest product %q (expected %q)", manifest.Product, "zero")
	}
	if manifest.Version == "" || strings.TrimSpace(manifest.Version) != manifest.Version {
		return ReleaseManifestV1{}, errors.New("release-manifest.json version must be a non-empty trimmed string")
	}
	if strings.HasPrefix(manifest.Version, "v") || strings.HasPrefix(manifest.Version, "V") {
		return ReleaseManifestV1{}, fmt.Errorf("release-manifest.json version %q must not include leading v prefix", manifest.Version)
	}
	if !lowercaseHexCommitPattern.MatchString(manifest.GitCommit) {
		return ReleaseManifestV1{}, fmt.Errorf("release-manifest.json git_commit %q must be a full lowercase hex SHA", manifest.GitCommit)
	}
	if len(manifest.Artifacts) == 0 {
		return ReleaseManifestV1{}, errors.New("release-manifest.json contains no artifacts")
	}
	seenNames := make(map[string]struct{}, len(manifest.Artifacts))
	for i, art := range manifest.Artifacts {
		if err := validateManifestArtifactV1(art); err != nil {
			return ReleaseManifestV1{}, fmt.Errorf("release-manifest.json artifact[%d]: %w", i, err)
		}
		if _, dup := seenNames[art.Name]; dup {
			return ReleaseManifestV1{}, fmt.Errorf("release-manifest.json contains duplicate artifact name %q", art.Name)
		}
		seenNames[art.Name] = struct{}{}
	}
	return manifest, nil
}

func validateManifestArtifactV1(art ReleaseArtifactV1) error {
	if !isSafeSingleFilename(art.Name) {
		return fmt.Errorf("invalid artifact filename %q", art.Name)
	}
	if strings.TrimSpace(art.OS) == "" || strings.ToLower(art.OS) != art.OS {
		return fmt.Errorf("invalid artifact os %q", art.OS)
	}
	if strings.TrimSpace(art.Arch) == "" || strings.ToLower(art.Arch) != art.Arch {
		return fmt.Errorf("invalid artifact arch %q", art.Arch)
	}
	if !lowercaseHexSHA256Pattern.MatchString(art.SHA256) {
		return fmt.Errorf("artifact %q archive sha256 must be 64-char lowercase hex", art.Name)
	}
	if !isSafeSingleFilename(art.BinaryName) {
		return fmt.Errorf("artifact %q has invalid binary_name %q", art.Name, art.BinaryName)
	}
	if !lowercaseHexSHA256Pattern.MatchString(art.BinarySHA256) {
		return fmt.Errorf("artifact %q binary_sha256 must be 64-char lowercase hex", art.Name)
	}
	return nil
}

func isSafeSingleFilename(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || path.Base(name) != name {
		return false
	}
	return true
}

// SelectArtifact chooses the best matching artifact for the target OS, arch,
// and preferred ABI (e.g. "gnu" or "musl"), falling back to "musl" when the
// preferred ABI is unavailable on Linux.
func (m ReleaseManifestV1) SelectArtifact(targetOS, targetArch, preferredABI string) (ReleaseArtifactV1, bool) {
	wantOS := strings.ToLower(strings.TrimSpace(targetOS))
	if wantOS == "" {
		wantOS = "linux"
	}
	wantArch := network.NormalizeKernelArch(targetArch)
	wantABI := strings.ToLower(strings.TrimSpace(preferredABI))

	var muslFallback *ReleaseArtifactV1
	var anyFallback *ReleaseArtifactV1
	for i := range m.Artifacts {
		art := m.Artifacts[i]
		if strings.ToLower(art.OS) != wantOS {
			continue
		}
		if network.NormalizeKernelArch(art.Arch) != wantArch {
			continue
		}
		artABI := strings.ToLower(strings.TrimSpace(art.ABI))
		if wantABI != "" && artABI == wantABI {
			return art, true
		}
		if artABI == "musl" && muslFallback == nil {
			copyArt := art
			muslFallback = &copyArt
		}
		if anyFallback == nil {
			copyArt := art
			anyFallback = &copyArt
		}
	}
	if muslFallback != nil {
		return *muslFallback, true
	}
	if wantABI == "" && anyFallback != nil {
		return *anyFallback, true
	}
	return ReleaseArtifactV1{}, false
}
