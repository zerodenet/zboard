package datastore

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

func TestCopyTablePreservesBinaryStorageAndTextComparisons(t *testing.T) {
	source, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	sourcePool, _ := source.DB()
	defer sourcePool.Close()
	target, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "target.db"))
	if err != nil {
		t.Fatal(err)
	}
	targetPool, _ := target.DB()
	defer targetPool.Close()
	schema := "CREATE TABLE copy_probe (id INTEGER PRIMARY KEY, name TEXT, payload BLOB)"
	if err := source.Exec(schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := target.Exec(schema).Error; err != nil {
		t.Fatal(err)
	}
	payload := []byte{0, 0xff, 0x80, 10, 42}
	if err := source.Exec("INSERT INTO copy_probe(id,name,payload) VALUES (1,?,?)", "文字", payload).Error; err != nil {
		t.Fatal(err)
	}
	if err := copyTableRows(source, target, "copy_probe"); err != nil {
		t.Fatal(err)
	}
	var row struct {
		Name    string
		Payload []byte
		Storage string
	}
	if err := target.Raw("SELECT name,payload,typeof(payload) AS storage FROM copy_probe WHERE name = ?", "文字").Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Name != "文字" || row.Storage != "blob" || !bytes.Equal(row.Payload, payload) {
		t.Fatal("copy changed text or binary representation", row)
	}
}

func TestCopyApplicationDataRejectsSourceInventoryFailure(t *testing.T) {
	source, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "closed-source.db"))
	if err != nil {
		t.Fatal(err)
	}
	sourcePool, _ := source.DB()
	if err := sourcePool.Close(); err != nil {
		t.Fatal(err)
	}
	target, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "target.db"))
	if err != nil {
		t.Fatal(err)
	}
	targetPool, _ := target.DB()
	defer targetPool.Close()
	if err := CopyApplicationData(source, target); err == nil {
		t.Fatal("source inspection failure treated as missing legacy tables")
	}
}

func TestDatabaseCopyDoesNotReuseDeletedResourceIDs(t *testing.T) {
	open := func() *gorm.DB {
		db, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "network.db"))
		if err != nil {
			t.Fatal(err)
		}
		pool, _ := db.DB()
		t.Cleanup(func() { _ = pool.Close() })
		if err := RunMigrations(db); err != nil {
			t.Fatal(err)
		}
		return db
	}
	source, target := open(), open()
	if err := source.Create(&model.NodeRetirement{NodeID: 12, Mode: "delete", State: "succeeded"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := source.Create(&model.ProtocolAccountingEndpoint{ID: 132, MultiplierMilli: 2000}).Error; err != nil {
		t.Fatal(err)
	}
	if err := source.Create(&model.Order{TradeNo: "historical-copy", PlanID: 42, PlanSKUID: 314, Status: "paid"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := WithCopyDestination(t.Context(), target, func(tx *gorm.DB) error {
		tables, err := MigrationTables(tx)
		if err != nil {
			return err
		}
		if err := ClearCopyDestinationRows(tx, tables); err != nil {
			return err
		}
		return CopyApplicationData(source, tx)
	}); err != nil {
		t.Fatal(err)
	}
	node := model.Node{Name: "new", Config: "{}"}
	if err := target.Create(&node).Error; err != nil || node.ID <= 12 {
		t.Fatal("deleted node ID was reused", node.ID, err)
	}
	endpoint := model.ProtocolEndpoint{NodeID: node.ID, Name: "new", RuntimeKey: "new", Protocol: "vless", Tags: "[]", OptionalConfig: "{}"}
	if err := target.Create(&endpoint).Error; err != nil || endpoint.ID <= 132 {
		t.Fatal("deleted protocol ID was reused", endpoint.ID, err)
	}
	group := model.NodeGroup{Name: "new", Code: "new"}
	if err := target.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	plan := model.Plan{Name: "new", Slug: "new", NodeGroupID: group.ID}
	if err := target.Create(&plan).Error; err != nil || plan.ID <= 42 {
		t.Fatal("deleted plan ID was reused", plan.ID, err)
	}
	sku := model.PlanSKU{PlanID: plan.ID, Code: "new", Name: "new"}
	if err := target.Create(&sku).Error; err != nil || sku.ID <= 314 {
		t.Fatal("deleted SKU ID was reused", sku.ID, err)
	}
}
