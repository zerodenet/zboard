package commercestore

import (
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/entitlementstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This bounds materialized rows and bind variables, not the number of rights
// that a plan revision can update. All pages retain one enclosing transaction.
const planSubscriptionSyncPageSize = 128

const planQuotaSyncPredicate = "ended_at IS NULL AND end_at > ? AND (status = ? OR (status = ? AND ends_on_quota_exhaustion = ? AND flow_used >= flow_total))"
const planGroupSyncPredicate = "status IN ? AND ((ended_at IS NULL AND end_at > ? AND (ends_on_quota_exhaustion = ? OR flow_used < flow_total)) OR (lifecycle IN ? AND COALESCE(ended_at,end_at) > ? AND end_reason <> ?))"

type planSubscriptionSyncScope struct {
	planID         uint
	groupID        uint
	groupCondition string
	now            time.Time
	grace          time.Duration
	group, quota   bool
	lastLockedID   uint
}

// The caller already holds the plan lock used by purchase/renewal/replacement.
// Lock the entire union of subscription authorities before taking endpoint,
// credential or publication locks. Locking just each next page after writing
// the preceding page would introduce a new reverse lock order.
func preparePlanSubscriptionSync(tx *gorm.DB, before, next commerce.Plan, groupsChanged, syncQuota, syncReset bool) (planSubscriptionSyncScope, error) {
	scope := planSubscriptionSyncScope{planID: next.ID, now: tx.NowFunc().UTC(), group: groupsChanged, quota: syncQuota || syncReset}
	if !scope.group && !scope.quota {
		return scope, nil
	}
	if scope.group {
		switch {
		case before.NodeGroupID == next.NodeGroupID:
			scope.groupCondition, scope.groupID = "node_group_id = ? AND ", before.NodeGroupID
		case len(next.AccessGroupIDs()) == 1:
			scope.groupCondition, scope.groupID = "node_group_id <> ? AND ", next.NodeGroupID
		}
		var err error
		scope.grace, err = entitlementstore.RecoveryGracePeriod(tx)
		if err != nil {
			return scope, err
		}
	}
	for {
		query := tx.Model(&model.Subscription{}).Where("plan_id = ? AND id > ?", scope.planID, scope.lastLockedID)
		switch {
		case scope.group && scope.quota:
			args := append(scope.groupArguments(), scope.quotaArguments()...)
			query = query.Where("("+scope.groupPredicate()+") OR ("+planQuotaSyncPredicate+")", args...)
		case scope.group:
			query = query.Where(scope.groupPredicate(), scope.groupArguments()...)
		default:
			query = query.Where(planQuotaSyncPredicate, scope.quotaArguments()...)
		}
		var ids []uint
		if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id ASC").Limit(planSubscriptionSyncPageSize).Pluck("id", &ids).Error; err != nil {
			return scope, err
		}
		if len(ids) == 0 {
			return scope, nil
		}
		scope.lastLockedID = ids[len(ids)-1]
	}
}

func (s planSubscriptionSyncScope) groupPredicate() string {
	return s.groupCondition + planGroupSyncPredicate
}

func (s planSubscriptionSyncScope) groupArguments() []any {
	args := []any{[]string{"active", "expired"}, s.now, false, []string{"renewable", ""}, s.now.Add(-s.grace), "canceled"}
	if s.groupCondition != "" {
		return append([]any{s.groupID}, args...)
	}
	return args
}
func (s planSubscriptionSyncScope) quotaArguments() []any {
	return []any{s.now, "active", "expired", false}
}

func (s planSubscriptionSyncScope) page(tx *gorm.DB, after uint, group bool) ([]model.Subscription, error) {
	query := tx.Model(&model.Subscription{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("plan_id = ? AND id > ? AND id <= ?", s.planID, after, s.lastLockedID)
	if group {
		query = query.Where(s.groupPredicate(), s.groupArguments()...).Select("id", "plan_id", "node_group_id")
	} else {
		query = query.Where(planQuotaSyncPredicate, s.quotaArguments()...).Select("id", "user_id", "plan_id", "plan_sku_id", "node_group_id", "entitlement_epoch", "status", "start_at", "end_at", "ended_at", "end_reason", "ends_on_quota_exhaustion", "flow_used", "flow_total", "cycle_start_used", "reset_quota_bytes", "reset_policy", "next_reset_at")
	}
	var rows []model.Subscription
	err := query.Order("id ASC").Limit(planSubscriptionSyncPageSize).Find(&rows).Error
	return rows, err
}
