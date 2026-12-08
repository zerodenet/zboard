package credentialstore

import (
	"fmt"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The primary group is the existing subscription entitlement. Additional
// groups follow the plan only while the subscription uses that plan's primary
// group. Standalone or historical grants with a different group keep their scope.
func SubscriptionGroupMatch(subscription, group string) string {
	return fmt.Sprintf("(%[1]s.node_group_id > 0 AND (%[1]s.node_group_id = %[2]s OR EXISTS (SELECT 1 FROM plan_node_groups extra JOIN plans access_plan ON access_plan.id = extra.plan_id WHERE extra.plan_id = %[1]s.plan_id AND access_plan.node_group_id = %[1]s.node_group_id AND extra.node_group_id = %[2]s)))", subscription, group)
}

func PlanGroupMatch(plan, group string) string {
	return fmt.Sprintf("((%[1]s.node_group_id > 0 AND %[1]s.node_group_id = %[2]s) OR EXISTS (SELECT 1 FROM plan_node_groups extra WHERE extra.plan_id = %[1]s.id AND extra.node_group_id = %[2]s))", plan, group)
}

func SubscriptionCredentialMatch(subscription, endpoint string) string {
	return "EXISTS (SELECT 1 FROM " + CredentialMembershipSQL + " AS allowed_membership WHERE allowed_membership.protocol_endpoint_id = " + endpoint + " AND " + SubscriptionGroupMatch(subscription, "allowed_membership.node_group_id") + ")"
}

// SubscriptionGroupIDs uses the same policy as the correlated SQL predicate.
// Callers doing current reads pass their existing locking clause.
func SubscriptionGroupIDs(tx *gorm.DB, sub model.Subscription, lock ...clause.Locking) ([]uint, error) {
	if sub.NodeGroupID == 0 {
		return nil, nil
	}
	if sub.PlanID == 0 {
		return []uint{sub.NodeGroupID}, nil
	}
	query := tx.Table("plan_node_groups AS extra").Joins("JOIN plans ON plans.id = extra.plan_id").
		Where("extra.plan_id = ? AND plans.node_group_id = ?", sub.PlanID, sub.NodeGroupID).
		Order("extra.node_group_id")
	if len(lock) > 0 {
		query = query.Clauses(lock[0])
	}
	var extra []uint
	if err := query.Pluck("extra.node_group_id", &extra).Error; err != nil {
		return nil, err
	}
	return append([]uint{sub.NodeGroupID}, extra...), nil
}
