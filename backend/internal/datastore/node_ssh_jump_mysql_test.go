package datastore_test

import (
	"testing"

	"github.com/zerodenet/zboard/backend/internal/datastore"
	"github.com/zerodenet/zboard/backend/internal/model"
)

func TestMySQLNodeSSHJumpMigrationRecoversMissingReceipt(t *testing.T) {
	db, sqlDB := hourlyMySQLFixture(t)
	if err := datastore.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	const version = "0099_node_ssh_jump.up.sql"
	jumpID := uint(123)
	node := model.Node{Name: "jump target", Config: "{}", SSHJumpNodeID: &jumpID}
	// The reference is an application-managed ID without a database FK.
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("DELETE FROM schema_migrations WHERE version = ?", version); err != nil {
		t.Fatal(err)
	}
	if err := datastore.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := sqlDB.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", version).Scan(&count); err != nil || count != 1 {
		t.Fatalf("migration receipts=%d, error=%v", count, err)
	}
	var stored model.Node
	if err := db.First(&stored, node.ID).Error; err != nil || stored.SSHJumpID() != jumpID {
		t.Fatalf("stored jump=%d, error=%v", stored.SSHJumpID(), err)
	}
}
