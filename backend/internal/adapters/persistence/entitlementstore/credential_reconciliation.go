package entitlementstore

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type GroupCredentialReconciliation struct {
	DB     *gorm.DB
	Issuer entitlements.CredentialIssuer
}

type NodeCredentialReconciliation struct {
	DB     *gorm.DB
	Issuer entitlements.CredentialIssuer
}

func (s NodeCredentialReconciliation) ReconcileNode(ctx context.Context, nodeID uint, now time.Time) error {
	if s.DB == nil || s.Issuer == nil {
		return entitlements.ErrCredentialReconciliationUnavailable
	}
	var groupIDs []uint
	if err := s.DB.WithContext(ctx).Table(networkstore.CredentialMembershipSQL+" AS node_group_endpoints").
		Distinct("node_group_endpoints.node_group_id").
		Joins("JOIN protocol_endpoints ON protocol_endpoints.id = node_group_endpoints.protocol_endpoint_id").
		Where("protocol_endpoints.node_id = ? AND protocol_endpoints.is_active = ?", nodeID, true).
		Order("node_group_endpoints.node_group_id asc").
		Pluck("node_group_endpoints.node_group_id", &groupIDs).Error; err != nil {
		return err
	}
	groups := GroupCredentialReconciliation{DB: s.DB, Issuer: s.Issuer}
	for _, groupID := range groupIDs {
		if err := groups.ReconcileGroup(ctx, groupID, now); err != nil {
			return err
		}
	}
	return nil
}

func (s GroupCredentialReconciliation) ReconcileGroup(ctx context.Context, groupID uint, now time.Time) error {
	if s.DB == nil || s.Issuer == nil {
		return entitlements.ErrCredentialReconciliationUnavailable
	}
	var subscriptions []model.Subscription
	if err := RunCredentialTransaction(ctx, s.DB, func(tx *gorm.DB) error {
		var groupEndpointIDs []uint
		if err := tx.Model(&model.NodeGroupEndpoint{}).
			Where("node_group_id = ?", groupID).
			Order("protocol_endpoint_id ASC").
			Pluck("protocol_endpoint_id", &groupEndpointIDs).Error; err != nil {
			return err
		}
		if len(groupEndpointIDs) > 0 {
			var lockedEndpoints []model.ProtocolEndpoint
			if err := credentialstore.CurrentResourceReadError(tx.Unscoped().
				Model(&model.ProtocolEndpoint{}).
				Clauses(credentialstore.CurrentResourceReadLock(tx)).
				Select("id, is_active, service_kind").
				Where("id IN ?", groupEndpointIDs).
				Order("id ASC").
				Find(&lockedEndpoints).Error); err != nil {
				return err
			}
		}
		active := tx.Model(&model.Subscription{}).
			Where(credentialstore.SubscriptionGroupMatch("subscriptions", "?"), groupID, groupID).
			Where("status = ? AND end_at > ? AND flow_used < flow_total", "active", now)
		activeSubscriptionIDs := active.Session(&gorm.Session{}).Select("id")
		stillGranted := "EXISTS (SELECT 1 FROM subscriptions grant_sub WHERE grant_sub.id = protocol_credentials.subscription_id AND " +
			credentialstore.SubscriptionCredentialMatch("grant_sub", "protocol_credentials.protocol_endpoint_id") + ")"
		if err := tx.Model(&model.ProtocolCredential{}).
			Where("subscription_id IN (?)", activeSubscriptionIDs).
			Where("NOT "+stillGranted).
			Where("material_version = 0 AND status IN ? AND revoked_at IS NULL", []string{"active", "prepared"}).
			Updates(map[string]interface{}{"status": "revoked", "revoked_at": now}).Error; err != nil {
			return err
		}
		return active.Order("id asc").Find(&subscriptions).Error
	}); err != nil {
		return err
	}
	return s.ensureSubscriptions(ctx, subscriptions)
}

func (s GroupCredentialReconciliation) ensureSubscriptions(ctx context.Context, subscriptions []model.Subscription) error {
	ordered := append([]model.Subscription(nil), subscriptions...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	for _, subscription := range ordered {
		current, err := subscriptionCredentialsCurrent(s.DB.WithContext(ctx), subscription, s.Issuer)
		if err != nil {
			return err
		}
		if current {
			if err := reconcileKernelPolicy(ctx, s.DB, subscription.ID); err != nil {
				return err
			}
			continue
		}
		err = RunCredentialTransaction(ctx, s.DB, func(tx *gorm.DB) error {
			_, err := EnsureCredentials(tx, subscription, s.Issuer)
			return err
		})
		if err == nil {
			if err := reconcileKernelPolicy(ctx, s.DB, subscription.ID); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, ErrCredentialLockTimeout) {
			current, checkErr := subscriptionCredentialsCurrent(s.DB.WithContext(ctx), subscription, s.Issuer)
			if checkErr == nil && current {
				if err := reconcileKernelPolicy(ctx, s.DB, subscription.ID); err != nil {
					return err
				}
				continue
			}
			if checkErr != nil {
				return errors.Join(err, checkErr)
			}
		}
		return err
	}
	return nil
}

func subscriptionCredentialsCurrent(db *gorm.DB, subscription model.Subscription, issuer entitlements.CredentialIssuer) (bool, error) {
	if subscription.CredentialMaterialMode == 1 {
		var root model.ProtocolCredential
		if err := db.Where("subscription_id=? AND current_scope=1 AND material_scope=1", subscription.ID).Limit(1).Find(&root).Error; err != nil {
			return false, err
		}
		if root.ID != 0 {
			return root.MaterialGroupID == subscription.NodeGroupID && root.MaterialVersion == 1 && root.EntitlementEpoch == subscription.EntitlementEpoch && root.Status == "active" && root.RevokedAt == nil && root.ExpiresAt.Equal(subscription.EndAt), nil
		}

		return false, nil
	}

	var endpoints []model.ProtocolEndpoint
	groups, err := credentialstore.SubscriptionGroupIDs(db, subscription)
	if err != nil {
		return false, err
	}
	if err := db.Model(&model.ProtocolEndpoint{}).Distinct("protocol_endpoints.*").
		Joins(networkstore.CredentialMembershipJoin("node_group_endpoints.protocol_endpoint_id = protocol_endpoints.id")).
		Where("node_group_endpoints.node_group_id IN ? AND protocol_endpoints.is_active = ?", groups, true).
		Order("protocol_endpoints.sort_order asc, protocol_endpoints.id asc").
		Find(&endpoints).Error; err != nil {
		return false, err
	}
	endpointIDs := make([]uint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if issuer.Supports(endpoint.Protocol) {
			endpointIDs = append(endpointIDs, endpoint.ID)
		}
	}
	if len(endpointIDs) == 0 {
		return true, nil
	}
	var credentials []model.ProtocolCredential
	if err := db.Where("subscription_id = ? AND protocol_endpoint_id IN ? AND current_scope = ? AND entitlement_epoch = ?", subscription.ID, endpointIDs, 1, subscription.EntitlementEpoch).Find(&credentials).Error; err != nil {
		return false, err
	}
	credentialsByEndpoint := make(map[uint]model.ProtocolCredential, len(credentials))
	for _, credential := range credentials {
		credentialsByEndpoint[credential.ProtocolEndpointID] = credential
	}
	for _, endpoint := range endpoints {
		if !issuer.Supports(endpoint.Protocol) {
			continue
		}
		credential, exists := credentialsByEndpoint[endpoint.ID]
		if !exists || credential.UserID != subscription.UserID || credential.NodeID != endpoint.NodeID ||
			credential.ListenPort != endpoint.Port || credential.PublicPort != endpoint.PublicPort ||
			credential.Status != issuer.Status(endpoint.Protocol, endpoint.MieruPrincipalReady) ||
			!credential.ExpiresAt.Equal(subscription.EndAt) || credential.RevokedAt != nil {
			return false, nil
		}
	}
	return true, nil
}
