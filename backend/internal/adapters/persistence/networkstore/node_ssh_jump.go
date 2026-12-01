package networkstore

import (
	"errors"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func validateNodeSSHJump(tx *gorm.DB, targetID, jumpID uint) error {
	invalid := func(detail string) error {
		return &network.NodeAdministrationValidation{
			Message: "SSH 跳板配置无效。",
			Fields:  map[string]string{"ssh_jump_node_id": detail},
		}
	}
	if targetID == jumpID {
		return invalid("不能将当前节点设为自己的跳板。")
	}
	// Both the target and proposed jump are locked by the same transaction.
	// A concurrent route change therefore cannot turn this into a chain.
	jump, err := lockNodeAdministration(tx, jumpID)
	if errors.Is(err, network.ErrNodeAdministrationNotFound) || errors.Is(err, network.ErrNodeAdministrationDeleting) {
		return invalid("所选跳板节点已不存在或正在删除。")
	}
	if err != nil {
		return err
	}
	if !jump.CanJumpSSH() {
		return invalid("请选择已验证 SSH、且通过直连管理的正常或维护节点。")
	}
	var dependent model.Node
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("ssh_jump_node_id = ? AND lifecycle_status <> ?", targetID, "archived").First(&dependent).Error
	switch {
	case err == nil:
		return invalid("当前节点已被用作跳板，不能再为它配置跳板。")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil
	default:
		return err
	}
}
