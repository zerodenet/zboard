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
)

func (s NodeRetirement) CheckNodeDeletion(ctx context.Context, actor, id uint) (out network.DeletionCheck, err error) {
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := providerAdmin(tx, actor); err != nil {
			if errors.Is(err, network.ErrProviderPermission) {
				return network.ErrResourcePermission
			}
			return err
		}
		var node model.Node
		if err := tx.First(&node, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				var retired model.NodeRetirement
				if rErr := tx.First(&retired, "node_id = ?", id).Error; rErr == nil && retired.Mode == "delete" && retired.State == "succeeded" {
					out = network.DeletionCheck{
						ID: id, Name: retired.NodeName, AlreadyDeleted: true,
						Blockers: []network.DeletionBlocker{}, Warnings: []network.DeletionBlocker{},
						Effects: []string{"该节点已删除，历史流量和账本保留，无需再次删除。"},
					}
					return nil
				}
				return network.ErrResourceNotFound
			}
			return err
		}
		out, err = buildNodeDeletionCheck(tx, node, false)
		return err
	})
	return
}

func buildNodeDeletionCheck(tx *gorm.DB, node model.Node, lock bool) (network.DeletionCheck, error) {
	check := network.DeletionCheck{
		ID:       node.ID,
		Name:     node.Name,
		Blockers: []network.DeletionBlocker{},
		Warnings: []network.DeletionBlocker{},
		Effects:  []string{},
	}
	var endpoints []uint
	if err := tx.Unscoped().Model(&model.ProtocolEndpoint{}).Where("node_id = ? AND service_kind <> ?", node.ID, "forward").Pluck("id", &endpoints).Error; err != nil {
		return check, err
	}
	blockers, expiredLeases, err := nodeRemovalBlockersWithOptions(tx, node.ID, endpoints, false, lock)
	if err != nil {
		return check, err
	}

	if blockers["shared_certificate_references"] > 0 {
		var refs []struct {
			CertName     string
			EndpointName string
			OtherNode    string
		}
		if err := tx.Table("certificate_protocol_endpoints AS c").
			Select("m.name AS cert_name, p.name AS endpoint_name, n.name AS other_node").
			Joins("JOIN managed_certificates AS m ON m.id = c.managed_certificate_id").
			Joins("JOIN protocol_endpoints AS p ON p.id = c.protocol_endpoint_id").
			Joins("JOIN nodes AS n ON n.id = p.node_id").
			Where("m.node_id = ? AND p.node_id <> ?", node.ID, node.ID).
			Order("m.id, p.id").Limit(5).Scan(&refs).Error; err != nil {
			return check, err
		}
		parts := make([]string, 0, len(refs))
		for _, ref := range refs {
			parts = append(parts, fmt.Sprintf("证书“%s”→ %s / %s", ref.CertName, ref.OtherNode, ref.EndpointName))
		}
		detail := ""
		if len(parts) > 0 {
			detail = "（" + strings.Join(parts, "；") + "）"
		}
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "shared_certificate_references",
			Message: fmt.Sprintf("本节点托管证书仍被其他节点的 %d 个协议引用%s，请先在证书或协议设置中解除跨节点关联。", blockers["shared_certificate_references"], detail),
			Href:    "/admin/certificates",
		})
	}
	if blockers["node_publication"] > 0 {
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "node_publication",
			Message: "该节点当前有正在执行中的配置发布任务，请等待发布完成或超时后再删除。",
			Href:    "/admin/runtime-jobs?queue=node_publish",
		})
	}
	if blockers["kernel_operations"] > 0 || blockers["protocol_deployments"] > 0 || blockers["unverified_jobs"] > 0 {
		total := blockers["kernel_operations"] + blockers["protocol_deployments"] + blockers["unverified_jobs"]
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "running_jobs",
			Message: fmt.Sprintf("该节点仍有 %d 项运行中或待核验的后台任务（内核/部署/系统作业），请等待结束或前往运行状态处理。", total),
			Href:    "/admin/runtime-jobs",
		})
	}
	if blockers["admin_tasks"] > 0 {
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "admin_tasks",
			Message: fmt.Sprintf("该节点或其协议仍在 %d 个进行中的批量任务中，请等待任务完成后再删除。", blockers["admin_tasks"]),
			Href:    "/admin/tasks",
		})
	}
	if blockers["active_dns"] > 0 || blockers["dns_operations"] > 0 {
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "active_dns",
			Message: "该节点有正在同步或待核验的托管 DNS 记录操作，请先在 DNS 管理中等待完成或核验。",
			Href:    "/admin/dns-records",
		})
	}
	if blockers["active_certificates"] > 0 || blockers["certificate_operations"] > 0 {
		check.Blockers = append(check.Blockers, network.DeletionBlocker{
			Code:    "active_certificates",
			Message: "该节点有正在签发/续期或待核验的托管证书操作，请先在证书管理中等待完成。",
			Href:    "/admin/certificates",
		})
	}

	if expiredLeases > 0 {
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "expired_publication_lease",
			Message: fmt.Sprintf("检测到 %d 条已过期的配置发布租约；确认删除时将直接放弃该过期发布并继续删除节点。", expiredLeases),
			Href:    "/admin/runtime-jobs?queue=node_publish",
		})
	}

	var jumpDependents []model.Node
	if err := tx.Select("id", "name").Where("ssh_jump_node_id = ? AND id <> ?", node.ID, node.ID).Order("id ASC").Find(&jumpDependents).Error; err != nil {
		return check, err
	}
	if len(jumpDependents) > 0 {
		names := make([]string, 0, min(len(jumpDependents), 3))
		for i := 0; i < len(jumpDependents) && i < 3; i++ {
			names = append(names, jumpDependents[i].Name)
		}
		label := strings.Join(names, "、")
		if len(jumpDependents) > 3 {
			label += fmt.Sprintf(" 等 %d 台", len(jumpDependents))
		}
		check.Warnings = append(check.Warnings, network.DeletionBlocker{
			Code:    "ssh_jump_dependents",
			Message: fmt.Sprintf("有 %d 台服务器（%s）将此节点设为 SSH 跳板机；删除节点后将自动清除它们的跳板机配置。", len(jumpDependents), label),
			Href:    "/admin/nodes",
		})
	}

	var entryCount, portForwardCount, dnsCount, certCount int64
	if err := tx.Model(&model.ProtocolEndpoint{}).Where("service_kind = ? AND (node_id = ? OR parent_protocol_id IN ?)", "forward", node.ID, nonEmptyUintSlice(endpoints)).Count(&entryCount).Error; err != nil {
		return check, err
	}
	if err := tx.Model(&model.PortForward{}).Where("node_id = ?", node.ID).Count(&portForwardCount).Error; err != nil {
		return check, err
	}
	if err := tx.Model(&model.ManagedDNSRecord{}).Where("node_id = ?", node.ID).Count(&dnsCount).Error; err != nil {
		return check, err
	}
	if err := tx.Model(&model.ManagedCertificate{}).Where("node_id = ?", node.ID).Count(&certCount).Error; err != nil {
		return check, err
	}

	check.Effects = append(check.Effects,
		fmt.Sprintf("删除该节点，并级联移除其下 %d 条协议服务、%d 条前置入口、%d 条端口转发、%d 条托管 DNS 与 %d 张托管证书记录，同时自动解除权限组与共享代理池绑定。", len(endpoints), entryCount, portForwardCount, dnsCount, certCount),
		"节点离线或 SSH 不可用时不会阻断面板删除：远端 Zero 与证书清理将尽力执行并逐项展示结果。",
		"历史流量与计费账本完整保留；若有其他节点依赖此节点作为跳板机，其跳板机字段将自动清空。",
	)
	_ = time.Second
	return check, nil
}

func nonEmptyUintSlice(ids []uint) []uint {
	if len(ids) == 0 {
		return []uint{0}
	}
	return ids
}
