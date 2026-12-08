package networkstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ProxyPoolMutations struct {
	DB *gorm.DB
}

func (s ProxyPoolMutations) CheckProxyPoolDeletion(ctx context.Context, actor, id uint) (out network.DeletionCheck, err error) {
	if s.DB == nil {
		return out, network.ErrProxyPoolMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := proxyPoolAdministrator(tx, actor); err != nil {
			return err
		}
		var row model.NodeProxyPool
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrProxyPoolNotFound
			}
			return err
		}
		out, err = proxyPoolDeletionCheck(tx, row)
		return err
	})
	return
}

func proxyPoolDeletionCheck(tx *gorm.DB, row model.NodeProxyPool) (network.DeletionCheck, error) {
	check := network.DeletionCheck{
		ID:       row.ID,
		Name:     row.Name,
		Blockers: []network.DeletionBlocker{},
		Warnings: []network.DeletionBlocker{},
		Effects:  []string{},
	}
	if row.NodeID > 0 {
		var node model.Node
		if err := tx.First(&node, row.NodeID).Error; err == nil && network.NodeManagementClosed(node.LifecycleStatus) {
			check.Blockers = append(check.Blockers, network.DeletionBlocker{
				Code:    "node_deleting",
				Message: fmt.Sprintf("关联服务器 #%d 正在删除或已删除，请先查看服务器删除结果。", node.ID),
				Href:    fmt.Sprintf("/admin/nodes?deletion=%d", node.ID),
			})
		}
	}
	var entries []model.NetworkEntry
	if err := tx.Where("proxy_pool_id = ?", row.ID).Order("id ASC").Find(&entries).Error; err != nil {
		return check, err
	}
	var enabledNames []string
	var disabledCount int
	for _, entry := range entries {
		if entry.Enabled {
			enabledNames = append(enabledNames, entry.Name)
		} else {
			disabledCount++
		}
	}
	if len(enabledNames) > 0 {
		preview := strings.Join(enabledNames[:min(len(enabledNames), 3)], "、")
		if len(enabledNames) > 3 {
			preview += fmt.Sprintf(" 等 %d 条", len(enabledNames))
		}
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "enabled_network_entries",
			Message: fmt.Sprintf("仍有 %d 条已启用的前置入口（%s）正在通过此代理池转发，请先停用或切换它们的转发路径。", len(enabledNames), preview),
			Href:    "/admin/protocols?kind=forward",
		})
	}
	if disabledCount > 0 {
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "disabled_network_entries",
			Message: fmt.Sprintf("有 %d 条已停用的前置入口仍指向此代理池；删除时将自动解除这些入口的代理池引用。", disabledCount),
			Href:    "/admin/protocols?kind=forward",
		})
	}
	var endpoints []model.ProtocolEndpoint
	if err := tx.Where("egress_proxy_pool_id = ?", row.ID).Order("id ASC").Find(&endpoints).Error; err != nil {
		return check, err
	}
	var activeEndpointNames []string
	var inactiveEndpointCount int
	for _, endpoint := range endpoints {
		if endpoint.IsActive {
			activeEndpointNames = append(activeEndpointNames, endpoint.Name)
		} else {
			inactiveEndpointCount++
		}
	}
	if len(activeEndpointNames) > 0 {
		preview := strings.Join(activeEndpointNames[:min(len(activeEndpointNames), 3)], "、")
		if len(activeEndpointNames) > 3 {
			preview += fmt.Sprintf(" 等 %d 条", len(activeEndpointNames))
		}
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "active_protocol_endpoints",
			Message: fmt.Sprintf("仍有 %d 条已启用的协议服务（%s）正在使用此代理池作为出站，请先停用或切换它们的出口。", len(activeEndpointNames), preview),
			Href:    "/admin/protocols",
		})
	}
	if inactiveEndpointCount > 0 {
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "inactive_protocol_endpoints",
			Message: fmt.Sprintf("有 %d 条已停用的协议服务仍指向此代理池；删除时将自动解除这些协议服务的出站引用。", inactiveEndpointCount),
			Href:    "/admin/protocols",
		})
	}
	var bindings int64
	if err := tx.Model(&model.NodeProxyPoolBinding{}).Where("proxy_pool_id = ?", row.ID).Count(&bindings).Error; err != nil {
		return check, err
	}
	check.Effects = append(check.Effects,
		fmt.Sprintf("删除此共享代理池及 %d 个服务器绑定关系。", bindings),
		"受影响服务器将排队同步配置，撤除该代理池出站组。",
	)
	return check, nil
}

func (s ProxyPoolMutations) LoadProxyPoolMutation(ctx context.Context, actor, id uint) (out network.ProxyPoolMutationSnapshot, err error) {
	if s.DB == nil {
		return out, network.ErrProxyPoolMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := proxyPoolAdministrator(tx, actor); err != nil {
			return err
		}
		var row model.NodeProxyPool
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrProxyPoolNotFound
			}
			return err
		}
		out = proxyPoolMutationSnapshot(row)
		return nil
	})
	return
}

func (s ProxyPoolMutations) CommitProxyPoolMutation(ctx context.Context, actor uint, before *network.ProxyPoolMutationSnapshot, change network.ProxyPoolMutationChange) (out network.ProxyPoolRecord, err error) {
	if s.DB == nil {
		return out, network.ErrProxyPoolMutationUnavailable
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if change.NodeID > 0 {
			var node model.Node
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&node, change.NodeID).Error; err != nil {
				return &network.ProxyPoolMutationValidation{Message: "节点不存在"}
			}
			if network.NodeManagementClosed(node.LifecycleStatus) {
				return &network.ProxyPoolMutationValidation{Message: "节点正在删除"}
			}
		}

		var row model.NodeProxyPool
		if before != nil {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, before.Pool.ID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return network.ErrProxyPoolNotFound
				}
				return err
			}
			if row.Revision != before.Pool.Revision {
				return network.ErrProxyPoolConflict
			}
		} else {
			row.NodeID = 0
			row.SyncIntervalSeconds = network.ProxyPoolDefaultSyncInterval
		}
		admin, err := providerAdmin(tx, actor)
		if err != nil {
			if errors.Is(err, network.ErrProviderPermission) {
				return network.ErrProxyPoolMutationPermission
			}
			return err
		}

		if change.Delete {
			check, checkErr := proxyPoolDeletionCheck(tx, row)
			if checkErr != nil {
				return checkErr
			}
			if len(check.Blockers) > 0 {
				return &network.DeletionBlocked{Check: check}
			}
			if err := tx.Model(&model.NetworkEntry{}).Where("proxy_pool_id = ? AND enabled = ?", row.ID, false).Updates(map[string]interface{}{"proxy_pool_id": nil, "proxy_pool_selector": ""}).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.ProtocolEndpoint{}).Where("egress_proxy_pool_id = ? AND is_active = ?", row.ID, false).Updates(map[string]interface{}{"egress_proxy_pool_id": nil, "egress_pool_selector": "", "egress_protocol": ""}).Error; err != nil {
				return err
			}
			if e := publishSharedProxyPool(tx, row.ID, actor); e != nil {
				return e
			}
			if err := tx.Where("proxy_pool_id=?", row.ID).Delete(&model.NodeProxyPoolBinding{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&row).Error; err != nil {
				return err
			}
		} else {
			row.Name = change.Name
			if change.ReplaceConfig {
				row.Config = change.ConfigCiphertext
			}
			if row.Config == "" {
				return &network.ProxyPoolMutationValidation{Message: "请配置代理池成员"}
			}
			if change.ReplaceSubscription {
				applyProxyPoolSubscriptionChange(&row, change)
			}
			row.Revision++
			if before == nil {
				if err := tx.Omit("NodeID").Create(&row).Error; err != nil {
					return proxyPoolConstraintError(err)
				}
			} else if err := tx.Omit("NodeID").Save(&row).Error; err != nil {
				return proxyPoolConstraintError(err)
			}
			var entries []model.NetworkEntry
			if err := tx.Clauses(currentResourceReadLock(tx)).Where("proxy_pool_id = ?", row.ID).Order("id").Find(&entries).Error; err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.Network != "tcp" && !change.ConfigurationSupportsDatagram {
					message := strings.TrimSpace(change.ConfigurationDatagramError)
					if message == "" {
						message = "代理池不支持 UDP 转发"
					}
					return &network.ProxyPoolMutationValidation{Message: fmt.Sprintf("入口 %s: %s", entry.Name, message)}
				}
			}
		}

		if err := tx.Create(&model.AuditLog{
			UserID: &admin.ID, Actor: admin.Email, Action: "node_proxy_pool.update",
			Target: fmt.Sprintf("node_proxy_pool:%d", row.ID), Detail: fmt.Sprintf("node=%d revision=%d", row.NodeID, row.Revision),
		}).Error; err != nil {
			return err
		}
		if !change.Delete && change.NodeID > 0 {
			if e := bindSharedProxyPool(tx, change.NodeID, row.ID); e != nil {
				return e
			}
		}
		if err := publishSharedProxyPool(tx, row.ID, actor); err != nil {
			return err
		}

		out = proxyPoolRecordView(row)
		return nil
	})
	return
}

func proxyPoolAdministrator(tx *gorm.DB, actor uint) error {
	if _, err := providerAdmin(tx, actor); err != nil {
		if errors.Is(err, network.ErrProviderPermission) {
			return network.ErrProxyPoolMutationPermission
		}
		return err
	}
	return nil
}

func proxyPoolMutationSnapshot(row model.NodeProxyPool) network.ProxyPoolMutationSnapshot {
	return network.ProxyPoolMutationSnapshot{
		Pool: proxyPoolRecordView(row), ConfigCiphertext: row.Config,
		SubscriptionURLCiphertext: row.SubscriptionURL, SubscriptionUserAgent: row.SubscriptionUserAgent,
	}
}

func proxyPoolRecordView(row model.NodeProxyPool) network.ProxyPoolRecord {
	return network.ProxyPoolRecord{
		ID: row.ID, NodeID: row.NodeID, Name: row.Name, SubscriptionFormat: row.SubscriptionFormat,
		AutoSync: row.AutoSync, SyncIntervalSeconds: row.SyncIntervalSeconds,
		SubscriptionNodeCount: row.SubscriptionNodeCount, LastSyncAt: row.LastSyncAt, NextSyncAt: row.NextSyncAt,
		LastSyncError: row.LastSyncError, Revision: row.Revision, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func applyProxyPoolSubscriptionChange(row *model.NodeProxyPool, change network.ProxyPoolMutationChange) {
	if change.SubscriptionURLCiphertext == "" {
		row.SubscriptionURL, row.SubscriptionFormat, row.SubscriptionUserAgent = "", "", ""
		row.AutoSync, row.SyncIntervalSeconds, row.SubscriptionNodeCount = false, network.ProxyPoolDefaultSyncInterval, 0
		row.LastSyncAt, row.NextSyncAt, row.LastSyncError = nil, nil, ""
		return
	}
	row.SubscriptionURL = change.SubscriptionURLCiphertext
	row.SubscriptionFormat = change.SubscriptionFormat
	row.SubscriptionUserAgent = change.SubscriptionUserAgent
	row.AutoSync = change.AutoSync
	row.SyncIntervalSeconds = change.SyncIntervalSeconds
	if change.SubscriptionSourceChanged {
		row.SubscriptionNodeCount, row.LastSyncAt, row.LastSyncError = 0, nil, ""
	}
	if change.InitialSyncAt != nil {
		at := change.InitialSyncAt.UTC()
		row.LastSyncAt, row.SubscriptionNodeCount, row.LastSyncError = &at, change.InitialNodeCount, ""
		next := at.Add(time.Duration(row.SyncIntervalSeconds) * time.Second)
		row.NextSyncAt = &next
	} else if row.AutoSync {
		next := change.Now
		row.NextSyncAt = &next
	} else {
		row.NextSyncAt = nil
	}
}

func proxyPoolConstraintError(err error) error {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "duplicate") || strings.Contains(message, "unique constraint") {
		return &network.ProxyPoolMutationValidation{Message: "同一节点的代理池名称不能重复"}
	}
	return err
}
