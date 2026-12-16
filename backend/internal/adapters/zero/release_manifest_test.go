package zero

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseManifestV1ValidationAndSelection(t *testing.T) {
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
				"name":          "zero-linux-x86_64-musl.tar.gz",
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

	// 1. Valid manifest parses cleanly and preserves full dev version.
	manifest, err := ParseAndValidateReleaseManifestV1(rawManifest)
	if err != nil {
		t.Fatalf("expected valid manifest to pass, got: %v", err)
	}
	if manifest.Version != "0.0.3-dev.202612160925" || manifest.GitCommit != "7dbf6f543fa04cce8e7c5e920b2fba6b75d8f3f1" {
		t.Fatalf("unexpected manifest metadata: %+v", manifest)
	}
	art, ok := manifest.SelectArtifact("linux", "x86_64", "gnu")
	if !ok || art.Name != "zero-linux-x86_64-musl.tar.gz" || art.BinarySHA256 != hex.EncodeToString(binaryDigest[:]) {
		t.Fatalf("expected musl fallback for x86_64 -> amd64, got ok=%t art=%+v", ok, art)
	}

	// 2. Leading `v` in manifest version MUST be rejected.
	badVer := strings.Replace(string(rawManifest), `"0.0.3-dev.202612160925"`, `"v0.0.3"`, 1)
	if _, err := ParseAndValidateReleaseManifestV1([]byte(badVer)); err == nil {
		t.Fatal("expected leading v in manifest version to be rejected")
	}

	// 3. Path traversal in artifact filename MUST be rejected.
	badName := strings.Replace(string(rawManifest), `"zero-linux-x86_64-musl.tar.gz"`, `"../evil.tar.gz"`, 1)
	if _, err := ParseAndValidateReleaseManifestV1([]byte(badName)); err == nil {
		t.Fatal("expected path traversal artifact filename to be rejected")
	}

	// 4. Uppercase SHA-256 MUST be rejected.
	badSHA := strings.Replace(string(rawManifest), hex.EncodeToString(archiveDigest[:]), strings.ToUpper(hex.EncodeToString(archiveDigest[:])), 1)
	if _, err := ParseAndValidateReleaseManifestV1([]byte(badSHA)); err == nil {
		t.Fatal("expected uppercase sha256 to be rejected")
	}
}

func TestArtifactLoaderEnforcesArchiveAndBinarySHA256(t *testing.T) {
	binPayload := []byte("#!/bin/sh\necho zero\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "zero", Mode: 0o755, Size: int64(len(binPayload)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(binPayload)
	_ = tw.Close()
	_ = gz.Close()

	archivePath := filepath.Join(t.TempDir(), "zero-linux-x86_64-musl.tar.gz")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	archiveSum := sha256.Sum256(buf.Bytes())
	binarySum := sha256.Sum256(binPayload)

	loader := ArtifactLoader{}
	gotBin, gotSHA, err := loader.LoadBinary(t.Context(), ArtifactRelease{
		SHA256:               hex.EncodeToString(archiveSum[:]),
		ExpectedBinarySHA256: hex.EncodeToString(binarySum[:]),
		BinaryName:           "zero",
		Size:                 int64(buf.Len()),
		LocalPath:            archivePath,
	})
	if err != nil || string(gotBin) != string(binPayload) || gotSHA != hex.EncodeToString(binarySum[:]) {
		t.Fatalf("expected dual sha256 check to pass, got sha=%q err=%v", gotSHA, err)
	}

	// Archive SHA matches, but extracted binary SHA does NOT match -> must reject!
	if _, _, err := loader.LoadBinary(t.Context(), ArtifactRelease{
		SHA256:               hex.EncodeToString(archiveSum[:]),
		ExpectedBinarySHA256: strings.Repeat("a", 64),
		BinaryName:           "zero",
		Size:                 int64(buf.Len()),
		LocalPath:            archivePath,
	}); err == nil {
		t.Fatal("expected binary_sha256 mismatch to be rejected even when archive sha256 matches")
	}
}
