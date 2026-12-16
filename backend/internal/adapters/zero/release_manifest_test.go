package zero

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestMinisignAndReleaseManifestV1Verification(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyID := [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}

	archiveDigest := sha256.Sum256([]byte("fake-tar-gz-bytes"))
	binaryDigest := sha256.Sum256([]byte("fake-zero-elf-bytes"))
	manifestObj := map[string]any{
		"schema_version": 1,
		"product":        "zero",
		"version":        "0.0.3-dev.202612160925",
		"git_commit":     "7dbf6f543fa04cce8e7c5e920b2fba6b75d8f3f1",
		"extra_future":   "tolerated",
		"artifacts": []map[string]any{
			{
				"name":          "zero-linux-amd64-musl.tar.gz",
				"os":            "linux",
				"arch":          "amd64",
				"abi":           "musl",
				"features":      []string{"vless", "trojan", "connector"},
				"sha256":        hex.EncodeToString(archiveDigest[:]),
				"binary_name":   "zero",
				"binary_sha256": hex.EncodeToString(binaryDigest[:]),
				"extra_field":   true,
			},
		},
	}
	rawManifest, err := json.MarshalIndent(manifestObj, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	pubKey, rawSig := SignMinisignPrehashed(priv, keyID, rawManifest, "zero test release", "timestamp:1765848000\tfile:release-manifest.json")

	// 1. Valid signature + valid manifest succeeds and preserves full dev version.
	manifest, err := VerifyAndParseReleaseManifestV1(rawManifest, rawSig, pubKey)
	if err != nil {
		t.Fatalf("expected valid signed manifest to pass, got: %v", err)
	}
	if manifest.Version != "0.0.3-dev.202612160925" || manifest.GitCommit != "7dbf6f543fa04cce8e7c5e920b2fba6b75d8f3f1" {
		t.Fatalf("unexpected manifest metadata: %+v", manifest)
	}
	art, ok := manifest.SelectArtifact("linux", "x86_64", "gnu")
	if !ok || art.Name != "zero-linux-amd64-musl.tar.gz" || art.BinarySHA256 != hex.EncodeToString(binaryDigest[:]) {
		t.Fatalf("expected musl fallback for x86_64 -> amd64, got ok=%t art=%+v", ok, art)
	}

	// 2. Tampered manifest MUST fail signature verification (no silent downgrade).
	tampered := strings.Replace(string(rawManifest), "zero-linux-amd64-musl.tar.gz", "evil-linux-amd64-musl.tar.gz", 1)
	if _, err := VerifyAndParseReleaseManifestV1([]byte(tampered), rawSig, pubKey); err == nil {
		t.Fatal("expected tampered manifest to fail Minisign verification")
	}

	// 3. Wrong trusted public key MUST fail verification.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _ := SignMinisignPrehashed(otherPriv, [8]byte{9, 9, 9, 9, 9, 9, 9, 9}, rawManifest, "other", "other")
	if _, err := VerifyAndParseReleaseManifestV1(rawManifest, rawSig, otherPub); err == nil {
		t.Fatal("expected mismatched public key to fail Minisign verification")
	}

	// 4. Tampered trusted comment MUST fail global signature verification.
	tamperedSig := strings.Replace(string(rawSig), "file:release-manifest.json", "file:other.json", 1)
	if _, err := VerifyAndParseReleaseManifestV1(rawManifest, []byte(tamperedSig), pubKey); err == nil {
		t.Fatal("expected tampered trusted comment to fail global signature verification")
	}

	// 5. Missing public key MUST fail closed.
	if _, err := VerifyAndParseReleaseManifestV1(rawManifest, rawSig, ""); err == nil {
		t.Fatal("expected empty public key to fail closed")
	}

	// 6. Leading `v` in manifest version MUST be rejected.
	badVer := strings.Replace(string(rawManifest), `"0.0.3-dev.202612160925"`, `"v0.0.3"`, 1)
	_, badVerSig := SignMinisignPrehashed(priv, keyID, []byte(badVer), "test", "test")
	if _, err := VerifyAndParseReleaseManifestV1([]byte(badVer), badVerSig, pubKey); err == nil {
		t.Fatal("expected leading v in manifest version to be rejected")
	}
}
