package networkstore

import (
	"context"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type NodeCleanupGuard struct{ DB *gorm.DB }

func (s NodeCleanupGuard) TargetInUse(ctx context.Context, host string, port int, jumpID uint, fingerprint string) (bool, error) {
	db := s.DB.WithContext(ctx)
	query := db.Model(&model.Node{}).Where(sshCleanupIdentity(db, host, port, jumpID, fingerprint))
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count != 0, nil
}

// A private SSH address can name different machines behind different jumps.
// A matching pinned key still counts as shared regardless of the route.
func sshCleanupIdentity(db *gorm.DB, host string, port int, jumpID uint, fingerprint string) *gorm.DB {
	query := db.Session(&gorm.Session{NewDB: true}).
		Where("LOWER(TRIM(ssh_host)) = ? AND ssh_port = ?", strings.ToLower(strings.TrimSpace(host)), port)
	if jumpID == 0 {
		query = query.Where("ssh_jump_node_id IS NULL")
	} else {
		query = query.Where("ssh_jump_node_id = ?", jumpID)
	}
	identity := db.Session(&gorm.Session{NewDB: true}).Where(query)
	if fingerprint != "" {
		identity = identity.Or("ssh_host_key_fingerprint = ?", fingerprint)
	}
	return identity
}
