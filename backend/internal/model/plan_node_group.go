package model

// PlanNodeGroup adds access groups to the plan's original node_group_id.
type PlanNodeGroup struct {
	PlanID      uint `gorm:"primaryKey;autoIncrement:false"`
	NodeGroupID uint `gorm:"primaryKey;autoIncrement:false;index:idx_plan_node_groups_group"`
}
