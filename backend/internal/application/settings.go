package application

import (
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/platformstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/platform"
)

func (s *Services) SettingUpdate(cipher platform.SettingsCipher) platform.SettingUpdate {
	return platform.SettingUpdate{Repository: platformstore.SettingUpdate{DB: s.Identity.db, Cipher: cipher}}
}

func (s *Services) KernelReleaseProxy(cipher platform.SettingsCipher) platform.KernelReleaseProxy {
	return platform.KernelReleaseProxy{
		Repository: platformstore.KernelReleaseProxy{DB: s.Identity.db},
		Cipher:     cipher,
	}
}
