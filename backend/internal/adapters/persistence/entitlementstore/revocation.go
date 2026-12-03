package entitlementstore

import (
	"sort"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Callers own the subscription transaction. Read only routing identities;
// revocation does not need to materialize credential secrets.
func persistCredentialRevocation(tx *gorm.DB, query *gorm.DB, status string, now time.Time) error {
	_, err := persistCredentialRevocationWithPublisher(tx, query, status, now, networkstore.EnqueueNodePublication)
	return err
}

func persistCredentialRevocationWithPublisher(tx *gorm.DB, query *gorm.DB, status string, now time.Time, publish func(*gorm.DB, uint, uint, uint) error) (int, error) {
	var credentials []model.ProtocolCredential
	if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "node_id", "protocol_endpoint_id", "subscription_id", "material_version").Find(&credentials).Error; err != nil {
		return 0, err
	}
	if len(credentials) == 0 {
		return 0, nil
	}
	sort.Slice(credentials, func(i, j int) bool {
		if credentials[i].NodeID == credentials[j].NodeID {
			return credentials[i].ProtocolEndpointID < credentials[j].ProtocolEndpointID
		}
		return credentials[i].NodeID < credentials[j].NodeID
	})
	roots := map[uint]bool{}
	for _, c := range credentials {
		if c.MaterialVersion > 0 {
			roots[c.SubscriptionID] = true
		}
	}
	for sub := range roots {
		if err := networkstore.EnqueueSubscriptionPublications(tx, sub, 0); err != nil {
			return 0, err
		}
	}
	var lastNode uint
	for _, credential := range credentials {
		if credential.NodeID == lastNode {
			continue
		}
		if err := publish(tx, credential.NodeID, credential.ProtocolEndpointID, 0); err != nil {
			return 0, err
		}
		lastNode = credential.NodeID
	}
	updates := map[string]interface{}{"status": status, "updated_at": now}
	if status == "revoked" {
		updates["revoked_at"] = now
	}
	result := tx.Model(&model.ProtocolCredential{}).Where("id IN ?", credentialIDs(credentials)).Updates(updates)
	return int(result.RowsAffected), result.Error
}

func RevokeOutsideGroup(tx *gorm.DB, sub model.Subscription, now time.Time) error {
	var root model.ProtocolCredential
	if err := tx.Where("subscription_id=? AND current_scope=1 AND material_scope=1", sub.ID).Limit(1).Find(&root).Error; err != nil {
		return err
	}
	if root.ID != 0 {
		if err := reconcileMaterialGroup(tx, &root, sub); err != nil {
			return err
		}
	}

	groups, err := networkstore.CurrentSubscriptionGroupIDs(tx, sub)
	if err != nil {
		return err
	}
	ids, err := networkstore.CurrentCredentialEndpointIDs(tx, groups...)
	if err != nil {
		return err
	}
	query := tx.Model(&model.ProtocolCredential{}).
		Where("subscription_id = ? AND material_version=0 AND status IN ?", sub.ID, []string{"active", "prepared"})
	// An empty current scope revokes every old binding. NOT IN(NULL) would
	// silently retain them, and a derived membership read can be stale under RR.
	if len(ids) != 0 {
		query = query.Where("protocol_endpoint_id NOT IN ?", ids)
	}
	return persistCredentialRevocation(tx, query, "revoked", now)
}

func ExpireSubscriptionCredentials(tx *gorm.DB, subscriptionID uint, now time.Time) error {
	query := tx.Model(&model.ProtocolCredential{}).
		Where("subscription_id = ? AND status IN ?", subscriptionID, []string{"active", "prepared"})
	return persistCredentialRevocation(tx, query, "expired", now)
}

func ExpireInTransaction(tx *gorm.DB, userID uint, now time.Time) error {
	query := tx.Model(&model.Subscription{}).
		Where("ended_at IS NULL AND status = ? AND end_at > ? AND flow_used >= flow_total", "expired", now)
	if userID != 0 {
		query = query.Where("user_id = ?", userID)
	}
	if err := query.Update("status", "active").Error; err != nil {
		return err
	}
	query = tx.Model(&model.Subscription{}).Where("status = ? AND end_at <= ?", "active", now)
	if userID != 0 {
		query = query.Where("user_id = ?", userID)
	}
	if err := query.Update("status", "expired").Error; err != nil {
		return err
	}
	inactive := tx.Model(&model.Subscription{}).Select("id").Where("status <> ? OR end_at <= ? OR flow_used >= flow_total", "active", now)
	if userID != 0 {
		inactive = inactive.Where("user_id = ?", userID)
	}
	credentials := tx.Model(&model.ProtocolCredential{}).
		Where("status IN ? AND subscription_id IN (?)", []string{"active", "prepared"}, inactive)
	return persistCredentialRevocation(tx, credentials, "expired", now)
}

func credentialIDs(credentials []model.ProtocolCredential) []uint {
	ids := make([]uint, 0, len(credentials))
	for _, credential := range credentials {
		ids = append(ids, credential.ID)
	}
	return ids
}
