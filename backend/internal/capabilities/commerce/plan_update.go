package commerce

import (
	"context"
	"math"
	"slices"
	"strings"
)

type PlanRevisionError struct {
	Current  uint64
	Required bool
}

func (e *PlanRevisionError) Error() string {
	if e.Required {
		return "plan revision required"
	}
	return "plan revision conflict"
}

type PlanUpdateRepository interface {
	Update(context.Context, uint, uint, PlanUpdateRequest) (Plan, error)
}
type PlanUpdate struct{ Repository PlanUpdateRepository }

func (s PlanUpdate) Update(ctx context.Context, actor, id uint, request PlanUpdateRequest) (Plan, error) {
	if actor == 0 {
		return Plan{}, ErrPermission
	}
	if id == 0 {
		return Plan{}, ErrNotFound
	}
	return s.Repository.Update(ctx, actor, id, request)
}
func ApplyPlanUpdate(current Plan, req PlanUpdateRequest) (Plan, []string, error) {
	if req.ExpectedRevision == nil {
		return Plan{}, nil, &PlanRevisionError{Current: current.Revision, Required: true}
	}
	if *req.ExpectedRevision != current.Revision {
		return Plan{}, nil, &PlanRevisionError{Current: current.Revision}
	}
	if req.SyncTrafficQuota && req.TrafficBytes == nil {
		return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"traffic_bytes": "同步历史订阅需要明确指定流量配额。"})
	}
	if req.SyncResetPolicy && req.ResetPolicy == nil {
		return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"sync_reset_policy": "同步重置策略需要明确指定流量重置策略。"})
	}
	candidate := current
	fields := []string{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return Plan{}, nil, validationError("商品信息校验失败。", map[string]string{"name": "请输入商品名称。"})
		}
		candidate.Name = name
		fields = append(fields, "name")
	}
	if req.Slug != nil {
		slug := strings.ToLower(strings.TrimSpace(*req.Slug))
		if slug == "" {
			return Plan{}, nil, validationError("商品信息校验失败。", map[string]string{"slug": "请输入商品 Slug。"})
		}
		candidate.Slug = slug
		fields = append(fields, "slug")
	}
	if req.Summary != nil {
		candidate.Summary = strings.TrimSpace(*req.Summary)
		fields = append(fields, "summary")
	}
	if req.Description != nil {
		candidate.Description = strings.TrimSpace(*req.Description)
		fields = append(fields, "description")
	}
	if req.SortOrder != nil {
		candidate.SortOrder = *req.SortOrder
		fields = append(fields, "sort_order")
	}
	if req.NodeGroupID != nil || req.NodeGroupIDs != nil {
		var legacyID uint
		if req.NodeGroupID != nil {
			legacyID = *req.NodeGroupID
		}
		groupIDs, field, message := planGroupSelection(req.NodeGroupIDs, legacyID)
		if message != "" {
			return Plan{}, nil, validationError("商品信息校验失败。", map[string]string{field: message})
		}
		if req.NodeGroupIDs != nil || groupIDs[0] != current.NodeGroupID {
			candidate.NodeGroupID, candidate.NodeGroupIDs = groupIDs[0], groupIDs
		}
		fields = append(fields, "node_group_id")
	}
	if req.TrafficBytes != nil {
		if *req.TrafficBytes <= 0 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"traffic_bytes": "流量配额必须大于 0。"})
		}
		candidate.TrafficBytes = *req.TrafficBytes
		fields = append(fields, "traffic_bytes")
	}
	if req.SpeedLimitMbps != nil {
		if *req.SpeedLimitMbps < 0 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"speed_limit_mbps": "速率限制不能小于 0。"})
		}
		candidate.SpeedLimitMbps = *req.SpeedLimitMbps
		fields = append(fields, "speed_limit_mbps")
	}
	if req.MaxActiveSubscriptions != nil {
		if *req.MaxActiveSubscriptions < 0 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"max_active_subscriptions": "最大有效订阅数不能小于 0。"})
		}
		candidate.MaxActiveSubscriptions = *req.MaxActiveSubscriptions
		fields = append(fields, "max_active_subscriptions")
	}
	if req.IsRenewable != nil {
		candidate.IsRenewable = *req.IsRenewable
		fields = append(fields, "is_renewable")
	}
	if req.DeviceLimit != nil {
		if *req.DeviceLimit <= 0 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"device_limit": "设备数必须大于 0。"})
		}
		candidate.DeviceLimit = *req.DeviceLimit
		fields = append(fields, "device_limit")
	}
	if req.FamilyLimit != nil {
		if *req.FamilyLimit < 0 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"family_limit": "家庭共享人数不能小于 0。"})
		}
		candidate.FamilyLimit = *req.FamilyLimit
		fields = append(fields, "family_limit")
	}
	if req.ResetPolicy != nil {
		if *req.ResetPolicy < 0 || *req.ResetPolicy > 5 {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"reset_policy": "请选择有效的流量重置策略。"})
		}
		candidate.ResetPolicy = *req.ResetPolicy
		fields = append(fields, "reset_policy")
	}
	if req.TrafficCalcMode != nil {
		if !(*req.TrafficCalcMode >= 0 && *req.TrafficCalcMode <= 2) {
			return Plan{}, nil, validationError("套餐策略校验失败。", map[string]string{"traffic_calc_mode": "请选择有效的流量计算方式。"})
		}
		candidate.TrafficCalcMode = *req.TrafficCalcMode
		fields = append(fields, "traffic_calc_mode")
	}
	if req.IsActive != nil {
		candidate.IsActive = *req.IsActive
		fields = append(fields, "is_active")
	}
	if len(fields) == 0 {
		return Plan{}, nil, validationError("no valid update fields", nil)
	}

	candidate.Revision = current.Revision + 1
	return candidate, fields, nil
}

// SynchronizedPlanQuota retains the accounting baseline and all used bytes.
// An overused cycle keeps its usage; available quota is clamped by the reader.
func SynchronizedPlanQuota(cycleStartUsed, flowUsed, flowTotal, quota int64) (int64, error) {
	if quota <= 0 || cycleStartUsed < 0 || flowUsed < cycleStartUsed || flowTotal < cycleStartUsed || cycleStartUsed > math.MaxInt64-quota {
		return 0, validationError("历史订阅额度无法安全同步，请核对用量。", map[string]string{"sync_traffic_quota": "累计用量或新额度超出安全计算范围。"})
	}
	return cycleStartUsed + quota, nil
}
func ValidatePlanGroup(candidate Plan, request PlanUpdateRequest, exists, enabled, hasEndpoint bool) error {
	field := "node_group_id"
	if request.NodeGroupIDs != nil {
		field = "node_group_ids"
	}
	groupsChanged := request.NodeGroupID != nil || request.NodeGroupIDs != nil
	if groupsChanged && !exists {
		return validationError("商品信息校验失败。", map[string]string{field: "所选节点组不存在。"})
	}
	if candidate.IsActive && (request.IsActive != nil || groupsChanged) {
		if !exists || !enabled {
			return validationError("商品信息校验失败。", map[string]string{field: "已发布商品必须选择已启用的节点组。"})
		}
		if !hasEndpoint {
			return validationError("商品信息校验失败。", map[string]string{field: "已发布商品的节点组至少需要一个已启用协议端点。"})
		}
	}
	return nil
}

func planGroupSelection(multiple *[]uint, legacy uint) ([]uint, string, string) {
	if multiple == nil {
		if legacy == 0 {
			return nil, "node_group_id", "请选择节点组。"
		}
		return []uint{legacy}, "", ""
	}
	if len(*multiple) > 100 {
		return nil, "node_group_ids", "最多选择 100 个节点组。"
	}
	if len(*multiple) == 0 {
		return nil, "node_group_ids", "请至少选择一个节点组。"
	}
	seen := make(map[uint]bool, len(*multiple))
	ids := make([]uint, 0, len(*multiple))
	for _, id := range *multiple {
		if id == 0 {
			return nil, "node_group_ids", "请选择有效的节点组。"
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if legacy != 0 && legacy != ids[0] {
		return nil, "node_group_ids", "节点组参数不一致。"
	}
	slices.Sort(ids[1:])
	return ids, "", ""
}
