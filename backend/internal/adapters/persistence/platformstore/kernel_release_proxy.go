package platformstore

import (
	"context"
	"errors"

	"github.com/zerodenet/zboard/backend/internal/capabilities/platform"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type KernelReleaseProxy struct {
	DB *gorm.DB
}

func (k KernelReleaseProxy) Load(ctx context.Context) (string, bool, error) {
	if k.DB == nil {
		return "", false, nil
	}
	var row model.SystemConfig
	err := k.DB.WithContext(ctx).Where("config_key = ?", platform.KernelReleaseProxyConfigKey).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return row.Value, true, nil
}

func (k KernelReleaseProxy) Save(ctx context.Context, storedValue string) error {
	if k.DB == nil {
		return nil
	}
	var row model.SystemConfig
	err := k.DB.WithContext(ctx).Where("config_key = ?", platform.KernelReleaseProxyConfigKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row = model.SystemConfig{
			ConfigKey:   platform.KernelReleaseProxyConfigKey,
			Name:        "内核发布源下载代理",
			Value:       storedValue,
			ValueType:   "string",
			Description: "面板服务端拉取 Zero 发布版本、清单、校验文件与安装包时使用的专用 HTTP CONNECT / SOCKS5 出口配置（独立于节点管理连接）。",
			IsPublic:    false,
			IsSecret:    true,
			Revision:    1,
		}
		return k.DB.WithContext(ctx).Create(&row).Error
	}
	if err != nil {
		return err
	}
	return k.DB.WithContext(ctx).Model(&row).Updates(map[string]any{
		"value":     storedValue,
		"is_secret": true,
		"revision":  row.Revision + 1,
	}).Error
}
