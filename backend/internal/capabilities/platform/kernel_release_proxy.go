package platform

import (
	"context"
	"fmt"
	"strings"
)

const KernelReleaseProxyConfigKey = "kernel_release_download_proxy"

// KernelReleaseProxyRepository persists the encrypted panel-side kernel release
// download proxy configuration in system_configs.
type KernelReleaseProxyRepository interface {
	Load(ctx context.Context) (string, bool, error)
	Save(ctx context.Context, storedValue string) error
}

// KernelReleaseProxy manages reading and updating the encrypted panel-side
// kernel release download proxy configuration through the platform boundary.
type KernelReleaseProxy struct {
	Repository KernelReleaseProxyRepository
	Cipher     SettingsCipher
}

func (k KernelReleaseProxy) Load(ctx context.Context) (string, bool, error) {
	if k.Repository == nil {
		return "", false, nil
	}
	raw, found, err := k.Repository.Load(ctx)
	if err != nil || !found {
		return "", found, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return "", false, nil
	}
	if k.Cipher != nil && !strings.HasPrefix(trimmed, "{") {
		dec, err := k.Cipher.Decrypt(trimmed)
		if err != nil {
			return "", true, fmt.Errorf("解密发布源代理配置失败: %w", err)
		}
		return dec, true, nil
	}
	return trimmed, true, nil
}

func (k KernelReleaseProxy) Save(ctx context.Context, plaintext string) error {
	if k.Repository == nil {
		return nil
	}
	stored := plaintext
	if k.Cipher != nil && stored != "" {
		enc, err := k.Cipher.Encrypt(stored)
		if err != nil {
			return err
		}
		stored = enc
	}
	return k.Repository.Save(ctx, stored)
}
