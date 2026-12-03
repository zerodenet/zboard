package commercestore

import (
	"slices"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func replacePlanExtraGroups(tx *gorm.DB, planID uint, ids []uint) error {
	if err := tx.Where("plan_id = ?", planID).Delete(&model.PlanNodeGroup{}).Error; err != nil {
		return err
	}
	if len(ids) < 2 {
		return nil
	}
	rows := make([]model.PlanNodeGroup, 0, len(ids)-1)
	for _, id := range ids[1:] {
		rows = append(rows, model.PlanNodeGroup{PlanID: planID, NodeGroupID: id})
	}
	return tx.CreateInBatches(&rows, 100).Error
}

func planExtraGroups(tx *gorm.DB, planIDs []uint) (map[uint][]commerce.PlanGroupSummary, error) {
	out := make(map[uint][]commerce.PlanGroupSummary, len(planIDs))
	if len(planIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		PlanID uint
		commerce.PlanGroupSummary
	}
	err := tx.Table("plan_node_groups AS membership").
		Select("membership.plan_id, membership.node_group_id AS id, node_groups.name, node_groups.code, node_groups.is_enabled").
		Joins("LEFT JOIN node_groups ON node_groups.id = membership.node_group_id").
		Where("membership.plan_id IN ?", planIDs).Order("membership.node_group_id").Scan(&rows).Error
	for _, row := range rows {
		out[row.PlanID] = append(out[row.PlanID], row.PlanGroupSummary)
	}
	return out, err
}

func withPlanGroups(plan commerce.Plan, primary *commerce.PlanGroupSummary, extra []commerce.PlanGroupSummary) commerce.Plan {
	plan.NodeGroupIDs = append([]uint{}, plan.AccessGroupIDs()...)
	if primary != nil {
		plan.NodeGroups = []commerce.PlanGroupSummary{*primary}
	}
	for _, group := range extra {
		plan.NodeGroupIDs = append(plan.NodeGroupIDs, group.ID)
		plan.NodeGroups = append(plan.NodeGroups, group)
	}
	return plan
}

func validatePlanAccessGroups(tx *gorm.DB, candidate commerce.Plan, request commerce.PlanUpdateRequest) error {
	ids := slices.Clone(candidate.AccessGroupIDs())
	slices.Sort(ids)
	for _, id := range ids {
		exists, enabled, hasEndpoint, err := networkstore.CommerceGroupAvailability(tx, id)
		if err != nil {
			return err
		}
		if err := commerce.ValidatePlanGroup(candidate, request, exists, enabled, hasEndpoint); err != nil {
			return err
		}
	}
	return nil
}
