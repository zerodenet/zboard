package zero

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

const DefaultReleaseCacheMaxBytes int64 = 512 << 20

// CachedReleaseArtifact describes one verified release binary cached on the
// panel host for concurrent coalescing and fallback reuse when GitHub is
// unreachable.
type CachedReleaseArtifact struct {
	Version        string    `json:"version"`
	Tag            string    `json:"tag"`
	OS             string    `json:"os"`
	Arch           string    `json:"arch"`
	ABI            string    `json:"abi"`
	ArtifactName   string    `json:"artifact_name"`
	ArtifactSHA256 string    `json:"artifact_sha256"`
	BinaryName     string    `json:"binary_name"`
	BinarySHA256   string    `json:"binary_sha256"`
	GitCommit      string    `json:"git_commit,omitempty"`
	TrustSource    string    `json:"trust_source"`
	Size           int64     `json:"size"`
	CachedAt       time.Time `json:"cached_at"`
	LastUsedAt     time.Time `json:"last_used_at"`
}

// ReleaseCacheKey identifies a release binary by platform, version, and trusted digest.
type ReleaseCacheKey struct {
	Version        string
	Tag            string
	OS             string
	Arch           string
	ABI            string
	ArtifactName   string
	ArtifactSHA256 string
	BinaryName     string
	BinarySHA256   string
	GitCommit      string
	TrustSource    string
}

func (k ReleaseCacheKey) flightKey() string {
	return strings.Join([]string{
		strings.TrimSpace(k.Version),
		strings.ToLower(strings.TrimSpace(k.OS)),
		network.NormalizeKernelArch(k.Arch),
		strings.ToLower(strings.TrimSpace(k.ABI)),
		strings.ToLower(strings.TrimSpace(k.ArtifactSHA256)),
		strings.ToLower(strings.TrimSpace(k.BinarySHA256)),
	}, "|")
}

type releaseFlight struct {
	done      chan struct{}
	binary    []byte
	binarySHA string
	err       error
}

// VerifiedReleaseCache caches integrity-checked Zero release binaries on the
// panel host, coalesces concurrent downloads for identical platform/version
// tuples, re-verifies SHA-256 and ELF architecture on every hit, and enforces a
// bounded storage quota while protecting artifacts currently in use.
type VerifiedReleaseCache struct {
	Root     string
	MaxBytes int64

	ioMu      sync.Mutex
	flightsMu sync.Mutex
	flights   map[string]*releaseFlight
	inUseMu   sync.Mutex
	inUse     map[string]int
}

func NewVerifiedReleaseCache(root string, maxBytes int64) *VerifiedReleaseCache {
	if maxBytes <= 0 {
		maxBytes = DefaultReleaseCacheMaxBytes
	}
	return &VerifiedReleaseCache{
		Root:     strings.TrimSpace(root),
		MaxBytes: maxBytes,
		flights:  make(map[string]*releaseFlight),
		inUse:    make(map[string]int),
	}
}

func (c *VerifiedReleaseCache) Acquire(binarySHA string) func() {
	sha := strings.ToLower(strings.TrimSpace(binarySHA))
	if c == nil || !lowercaseHexSHA256Pattern.MatchString(sha) {
		return func() {}
	}
	c.inUseMu.Lock()
	if c.inUse == nil {
		c.inUse = make(map[string]int)
	}
	c.inUse[sha]++
	c.inUseMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.inUseMu.Lock()
			if c.inUse[sha] <= 1 {
				delete(c.inUse, sha)
			} else {
				c.inUse[sha]--
			}
			c.inUseMu.Unlock()
		})
	}
}

func (c *VerifiedReleaseCache) isInUse(binarySHA string) bool {
	c.inUseMu.Lock()
	defer c.inUseMu.Unlock()
	return c.inUse[strings.ToLower(strings.TrimSpace(binarySHA))] > 0
}

func (c *VerifiedReleaseCache) maxBytes() int64 {
	if c == nil || c.MaxBytes <= 0 {
		return DefaultReleaseCacheMaxBytes
	}
	return c.MaxBytes
}

func (c *VerifiedReleaseCache) binPath(binarySHA string) string {
	return filepath.Join(c.Root, strings.ToLower(binarySHA)+".bin")
}

func (c *VerifiedReleaseCache) metaPath(binarySHA string) string {
	return filepath.Join(c.Root, strings.ToLower(binarySHA)+".meta.json")
}

// FetchOrReuse returns a verified binary from cache when available, coalescing
// concurrent downloads for the same release/platform key into a single upstream
// fetch. Every cache hit re-verifies SHA-256 and ELF target architecture.
func (c *VerifiedReleaseCache) FetchOrReuse(
	ctx context.Context,
	key ReleaseCacheKey,
	fetchFn func(context.Context) ([]byte, string, error),
) ([]byte, string, bool, error) {
	if c == nil || c.Root == "" {
		bin, sha, err := fetchFn(ctx)
		return bin, sha, false, err
	}
	if bin, sha, ok := c.lookupVerified(key); ok {
		return bin, sha, true, nil
	}

	fk := key.flightKey()
	c.flightsMu.Lock()
	if c.flights == nil {
		c.flights = make(map[string]*releaseFlight)
	}
	if existing, ok := c.flights[fk]; ok {
		c.flightsMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, "", false, ctx.Err()
		case <-existing.done:
			if existing.err != nil {
				return nil, "", false, existing.err
			}
			return append([]byte(nil), existing.binary...), existing.binarySHA, true, nil
		}
	}
	flight := &releaseFlight{done: make(chan struct{})}
	c.flights[fk] = flight
	c.flightsMu.Unlock()

	defer func() {
		close(flight.done)
		c.flightsMu.Lock()
		delete(c.flights, fk)
		c.flightsMu.Unlock()
	}()

	// Re-check cache after acquiring leader slot.
	if bin, sha, ok := c.lookupVerified(key); ok {
		flight.binary = bin
		flight.binarySHA = sha
		return append([]byte(nil), bin...), sha, true, nil
	}

	bin, sha, err := fetchFn(ctx)
	if err != nil {
		flight.err = err
		return nil, "", false, err
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if err := verifyBinaryIntegrityAndArch(bin, sha, key.OS, key.Arch); err != nil {
		flight.err = err
		return nil, "", false, err
	}
	if key.BinarySHA256 != "" && sha != strings.ToLower(strings.TrimSpace(key.BinarySHA256)) {
		err = fmt.Errorf("制品二进制摘要 %s 与可信清单摘要 %s 不一致", sha, key.BinarySHA256)
		flight.err = err
		return nil, "", false, err
	}

	_ = c.Store(key, bin, sha)
	flight.binary = bin
	flight.binarySHA = sha
	return append([]byte(nil), bin...), sha, false, nil
}

func (c *VerifiedReleaseCache) lookupVerified(key ReleaseCacheKey) ([]byte, string, bool) {
	if c == nil || c.Root == "" {
		return nil, "", false
	}
	wantArch := network.NormalizeKernelArch(key.Arch)
	wantOS := strings.ToLower(strings.TrimSpace(key.OS))
	if wantOS == "" {
		wantOS = "linux"
	}
	wantABI := strings.ToLower(strings.TrimSpace(key.ABI))
	wantArchiveSHA := strings.ToLower(strings.TrimSpace(key.ArtifactSHA256))
	wantBinSHA := strings.ToLower(strings.TrimSpace(key.BinarySHA256))

	if wantBinSHA != "" && lowercaseHexSHA256Pattern.MatchString(wantBinSHA) {
		bin, meta, err := c.LoadVerifiedBySHA(wantBinSHA, key.Version, wantOS, wantArch, wantABI)
		if err == nil {
			if wantArchiveSHA == "" || meta.ArtifactSHA256 == wantArchiveSHA {
				return bin, wantBinSHA, true
			}
		}
		return nil, "", false
	}

	entries, err := c.List()
	if err != nil {
		return nil, "", false
	}
	for _, meta := range entries {
		if key.Version != "" && meta.Version != key.Version {
			continue
		}
		if wantOS != "" && meta.OS != wantOS {
			continue
		}
		if wantArch != "" && network.NormalizeKernelArch(meta.Arch) != wantArch {
			continue
		}
		if wantABI != "" && meta.ABI != wantABI {
			continue
		}
		if wantArchiveSHA != "" && meta.ArtifactSHA256 != wantArchiveSHA {
			continue
		}
		bin, _, loadErr := c.LoadVerifiedBySHA(meta.BinarySHA256, key.Version, wantOS, wantArch, wantABI)
		if loadErr == nil {
			return bin, meta.BinarySHA256, true
		}
	}
	return nil, "", false
}

// Store writes a verified release binary and metadata to the cache and enforces
// the storage limit without evicting entries currently marked in use.
func (c *VerifiedReleaseCache) Store(key ReleaseCacheKey, binary []byte, binarySHA string) error {
	if c == nil || c.Root == "" || len(binary) == 0 {
		return nil
	}
	sha := strings.ToLower(strings.TrimSpace(binarySHA))
	if !lowercaseHexSHA256Pattern.MatchString(sha) {
		return errors.New("无效的二进制摘要")
	}
	if err := verifyBinaryIntegrityAndArch(binary, sha, key.OS, key.Arch); err != nil {
		return err
	}

	c.ioMu.Lock()
	defer c.ioMu.Unlock()

	if err := os.MkdirAll(c.Root, 0o700); err != nil {
		return err
	}

	now := time.Now().UTC()
	osName := strings.ToLower(strings.TrimSpace(key.OS))
	if osName == "" {
		osName = "linux"
	}
	arch := network.NormalizeKernelArch(key.Arch)
	if arch == "" {
		arch = "amd64"
	}
	abi := strings.ToLower(strings.TrimSpace(key.ABI))
	if abi == "" {
		abi = "gnu"
	}
	binName := strings.TrimSpace(key.BinaryName)
	if binName == "" {
		binName = "zero"
	}
	meta := CachedReleaseArtifact{
		Version:        strings.TrimPrefix(strings.TrimSpace(key.Version), "v"),
		Tag:            strings.TrimSpace(key.Tag),
		OS:             osName,
		Arch:           arch,
		ABI:            abi,
		ArtifactName:   strings.TrimSpace(key.ArtifactName),
		ArtifactSHA256: strings.ToLower(strings.TrimSpace(key.ArtifactSHA256)),
		BinaryName:     binName,
		BinarySHA256:   sha,
		GitCommit:      strings.ToLower(strings.TrimSpace(key.GitCommit)),
		TrustSource:    strings.TrimSpace(key.TrustSource),
		Size:           int64(len(binary)),
		CachedAt:       now,
		LastUsedAt:     now,
	}
	if meta.Tag == "" && meta.Version != "" {
		meta.Tag = "v" + meta.Version
	}

	if err := writeAtomicCacheFile(c.Root, c.binPath(sha), binary); err != nil {
		return err
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomicCacheFile(c.Root, c.metaPath(sha), metaBytes); err != nil {
		return err
	}

	c.evictIfNeededLocked(sha)
	return nil
}

// LoadVerifiedBySHA reads a cached artifact by binary SHA-256, checks version,
// OS, architecture, ABI, ELF header, and recomputes SHA-256 before returning.
// Corrupted cache entries are quarantined/removed and never returned.
func (c *VerifiedReleaseCache) LoadVerifiedBySHA(binarySHA, expectedVersion, expectedOS, expectedArch string, expectedABI ...string) ([]byte, CachedReleaseArtifact, error) {
	if c == nil || c.Root == "" {
		return nil, CachedReleaseArtifact{}, errors.New("本地已校验制品缓存未配置")
	}
	sha := strings.ToLower(strings.TrimSpace(binarySHA))
	if !lowercaseHexSHA256Pattern.MatchString(sha) {
		return nil, CachedReleaseArtifact{}, errors.New("无效的缓存制品摘要")
	}

	metaRaw, err := os.ReadFile(c.metaPath(sha))
	if err != nil {
		return nil, CachedReleaseArtifact{}, fmt.Errorf("未找到已校验制品元数据: %w", err)
	}
	var meta CachedReleaseArtifact
	if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.BinarySHA256 != sha {
		c.removeEntry(sha)
		return nil, CachedReleaseArtifact{}, errors.New("缓存制品元数据损坏或摘要冲突，已拒绝下发")
	}
	wantVersion := strings.TrimPrefix(strings.TrimSpace(expectedVersion), "v")
	if wantVersion != "" && meta.Version != wantVersion {
		return nil, CachedReleaseArtifact{}, fmt.Errorf("缓存制品版本 %s 与目标版本 %s 不一致，已拒绝下发", meta.Version, wantVersion)
	}
	wantOS := strings.ToLower(strings.TrimSpace(expectedOS))
	if wantOS != "" && meta.OS != wantOS {
		return nil, CachedReleaseArtifact{}, fmt.Errorf("缓存制品系统 %s 与节点系统 %s 不匹配，已拒绝下发", meta.OS, wantOS)
	}
	wantArch := network.NormalizeKernelArch(expectedArch)
	if wantArch != "" && network.NormalizeKernelArch(meta.Arch) != wantArch {
		return nil, CachedReleaseArtifact{}, fmt.Errorf("缓存制品架构 %s 与节点架构 %s 不匹配，已拒绝下发", meta.Arch, wantArch)
	}
	wantABI := ""
	if len(expectedABI) > 0 {
		wantABI = strings.ToLower(strings.TrimSpace(expectedABI[0]))
	}
	if wantABI != "" && strings.ToLower(strings.TrimSpace(meta.ABI)) != wantABI {
		actualABI := strings.TrimSpace(meta.ABI)
		if actualABI == "" {
			actualABI = "unknown"
		}
		return nil, CachedReleaseArtifact{}, fmt.Errorf("缓存制品运行库 ABI %s 与节点需要的 %s 不兼容，已拒绝下发", actualABI, wantABI)
	}

	info, err := os.Lstat(c.binPath(sha))
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > binaryMaxBytes {
		c.removeEntry(sha)
		return nil, CachedReleaseArtifact{}, errors.New("缓存制品文件缺失或大小异常，已拒绝下发")
	}
	data, err := os.ReadFile(c.binPath(sha))
	if err != nil {
		return nil, CachedReleaseArtifact{}, err
	}
	if err := verifyBinaryIntegrityAndArch(data, sha, meta.OS, meta.Arch); err != nil {
		c.removeEntry(sha)
		return nil, CachedReleaseArtifact{}, fmt.Errorf("缓存制品校验失败（已清理损坏缓存，不会下发到节点）: %w", err)
	}

	// Best-effort touch LastUsedAt.
	meta.LastUsedAt = time.Now().UTC()
	if updated, mErr := json.MarshalIndent(meta, "", "  "); mErr == nil {
		_ = writeAtomicCacheFile(c.Root, c.metaPath(sha), updated)
	}
	return data, meta, nil
}

// List returns metadata for all intact cached release artifacts, newest first.
func (c *VerifiedReleaseCache) List() ([]CachedReleaseArtifact, error) {
	if c == nil || c.Root == "" {
		return []CachedReleaseArtifact{}, nil
	}
	entries, err := os.ReadDir(c.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []CachedReleaseArtifact{}, nil
		}
		return nil, err
	}
	out := make([]CachedReleaseArtifact, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".meta.json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.Root, entry.Name()))
		if err != nil {
			continue
		}
		var meta CachedReleaseArtifact
		if json.Unmarshal(raw, &meta) != nil || !lowercaseHexSHA256Pattern.MatchString(meta.BinarySHA256) {
			continue
		}
		info, statErr := os.Lstat(c.binPath(meta.BinarySHA256))
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != meta.Size {
			continue
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CachedAt.Equal(out[j].CachedAt) {
			return out[i].CachedAt.After(out[j].CachedAt)
		}
		return out[i].Version > out[j].Version
	})
	return out, nil
}

func (c *VerifiedReleaseCache) removeEntry(binarySHA string) {
	c.ioMu.Lock()
	defer c.ioMu.Unlock()
	if c.isInUse(binarySHA) {
		return
	}
	_ = os.Remove(c.binPath(binarySHA))
	_ = os.Remove(c.metaPath(binarySHA))
}

func (c *VerifiedReleaseCache) evictIfNeededLocked(protectSHA string) {
	items, err := c.List()
	if err != nil {
		return
	}
	var total int64
	for _, item := range items {
		total += item.Size
	}
	limit := c.maxBytes()
	if total <= limit {
		return
	}
	// Evict least-recently-used entries first, never evicting protected or in-use entries.
	sort.Slice(items, func(i, j int) bool {
		return items[i].LastUsedAt.Before(items[j].LastUsedAt)
	})
	for _, item := range items {
		if total <= limit {
			break
		}
		if item.BinarySHA256 == protectSHA || c.isInUse(item.BinarySHA256) {
			continue
		}
		_ = os.Remove(c.binPath(item.BinarySHA256))
		_ = os.Remove(c.metaPath(item.BinarySHA256))
		total -= item.Size
	}
}

func verifyBinaryIntegrityAndArch(binary []byte, expectedSHA, targetOS, targetArch string) error {
	if len(binary) == 0 || len(binary) > binaryMaxBytes {
		return errors.New("内核二进制大小超出允许范围")
	}
	sum := sha256.Sum256(binary)
	actualSHA := hex.EncodeToString(sum[:])
	if actualSHA != strings.ToLower(strings.TrimSpace(expectedSHA)) {
		return fmt.Errorf("SHA-256 摘要不匹配（实际 %s，期望 %s）", actualSHA[:12], expectedSHA[:min(12, len(expectedSHA))])
	}
	wantOS := strings.ToLower(strings.TrimSpace(targetOS))
	if wantOS == "" || wantOS == "linux" {
		if err := validateLinuxELFForArch(binary, targetArch); err != nil {
			return err
		}
	}
	return nil
}

// ValidateKernelBinaryForPlatform checks that an already integrity-verified
// local binary matches the target platform/architecture before distribution.
func ValidateKernelBinaryForPlatform(binary []byte, targetOS, targetArch string) error {
	if len(binary) == 0 || len(binary) > binaryMaxBytes {
		return errors.New("内核二进制大小超出允许范围")
	}
	wantOS := strings.ToLower(strings.TrimSpace(targetOS))
	if wantOS == "" || wantOS == "linux" {
		return validateLinuxELFForArch(binary, targetArch)
	}
	return nil
}

func validateLinuxELFForArch(binary []byte, targetArch string) error {
	file, err := elf.NewFile(bytes.NewReader(binary))
	if err != nil {
		return errors.New("制品不是有效的 Linux ELF 可执行文件")
	}
	defer file.Close()
	if file.Class != elf.ELFCLASS64 || file.Data != elf.ELFDATA2LSB || (file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN) {
		return errors.New("制品不是有效的 64 位 Linux 可执行文件")
	}
	wantArch := network.NormalizeKernelArch(targetArch)
	switch wantArch {
	case "", "amd64":
		if file.Machine != elf.EM_X86_64 {
			return fmt.Errorf("制品架构 %s 与目标 x86_64/amd64 不匹配", file.Machine.String())
		}
	case "arm64":
		if file.Machine != elf.EM_AARCH64 {
			return fmt.Errorf("制品架构 %s 与目标 arm64/aarch64 不匹配", file.Machine.String())
		}
	}
	loaded := false
	for _, prog := range file.Progs {
		if prog.Off > uint64(len(binary)) || prog.Filesz > uint64(len(binary))-prog.Off {
			return errors.New("制品 ELF 文件截断损坏")
		}
		if prog.Type == elf.PT_LOAD && prog.Flags&elf.PF_X != 0 {
			loaded = true
		}
	}
	if !loaded {
		return errors.New("制品缺少可执行 ELF 段")
	}
	return nil
}

func writeAtomicCacheFile(dir, target string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".cache-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, target); err != nil {
		// On Windows, os.Rename may fail if target exists and was read-only; remove and retry once.
		_ = os.Remove(target)
		if err2 := os.Rename(tmpName, target); err2 != nil {
			return err2
		}
	}
	cleanup = false
	return nil
}
