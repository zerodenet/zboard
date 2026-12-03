package commercestore

import (
	"fmt"
	"slices"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/entitlementstore"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

// The plan's current groups are the access policy for eligible subscriptions.
// Changes never rewrite paid terms or historical order facts.
// Existing credential revocation records its old node routing before new-group
// publication is queued. The normal publication worker prepares new bindings.
func synchronizePlanGroup(tx *gorm.DB, before, plan commerce.Plan, actor uint, scope planSubscriptionSyncScope) (int, error) {
	now := scope.now
	if scope.lastLockedID == 0 {
		return 0, nil
	}
	// Lock routes before credentials to share the order used by endpoint mutations.
	routes, err := networkstore.LockCurrentCredentialEndpointRoutes(tx, append(append([]uint{}, before.AccessGroupIDs()...), plan.AccessGroupIDs()...)...)
	if err != nil {
		return 0, err
	}
	var removedGroups []uint
	for _, group := range before.AccessGroupIDs() {
		if !slices.Contains(plan.AccessGroupIDs(), group) {
			removedGroups = append(removedGroups, group)
		}
	}
	removedEndpoints := make(map[uint]struct{})
	if len(removedGroups) > 0 {
		ids, err := networkstore.CurrentCredentialEndpointIDs(tx, removedGroups...)
		if err != nil {
			return 0, err
		}
		for _, id := range ids {
			removedEndpoints[id] = struct{}{}
		}
	}
	count := 0
	var after uint
	for {
		rows, err := scope.page(tx, after, true)
		if err != nil {
			return 0, err
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ID
		for _, sub := range rows {
			previous := sub.NodeGroupID
			sub.NodeGroupID = plan.NodeGroupID
			if previous != sub.NodeGroupID {
				if err := tx.Model(&sub).UpdateColumn("node_group_id", sub.NodeGroupID).Error; err != nil {
					return 0, err
				}
			}
			if err := entitlementstore.RevokeOutsideGroup(tx, sub, now); err != nil {
				return 0, err
			}
			if err := networkstore.EnqueueSubscriptionPublications(tx, sub.ID, actor); err != nil {
				return 0, err
			}
			if err := tx.Create(&model.AuditLog{UserID: &actor, Actor: fmt.Sprintf("admin:%d", actor), Action: "subscription.plan_group.sync", Target: fmt.Sprintf("subscription:%d", sub.ID), Detail: fmt.Sprintf("plan=%d revision=%d previous_group=%d node_group=%d delivery=pending_verification", plan.ID, plan.Revision, previous, plan.NodeGroupID)}).Error; err != nil {
				return 0, err
			}
		}
		count += len(rows)
	}
	var previousNode uint
	for _, route := range routes {
		if _, removed := removedEndpoints[route.EndpointID]; removed && route.NodeID != previousNode {
			if err := networkstore.EnqueueNodePublication(tx, route.NodeID, route.EndpointID, actor); err != nil {
				return 0, err
			}
			previousNode = route.NodeID
		}
	}
	return count, nil
}
