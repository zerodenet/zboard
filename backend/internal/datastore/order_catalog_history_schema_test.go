package datastore

import (
	"path/filepath"
	"testing"
)

func TestOrderCatalogHistoryMigrationKeepsOrdersAndPaymentReferences(t *testing.T) {
	db, err := OpenWithDriver(DriverSQLite, filepath.Join(t.TempDir(), "orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	t.Cleanup(func() { _ = pool.Close() })
	for _, statement := range []string{
		`CREATE TABLE schema_migrations(version TEXT PRIMARY KEY, applied_at DATETIME NOT NULL)`,
		`CREATE TABLE plans(id INTEGER PRIMARY KEY)`,
		`CREATE TABLE plan_skus(id INTEGER PRIMARY KEY)`,
		`CREATE TABLE orders(id INTEGER PRIMARY KEY, plan_id INTEGER NOT NULL, plan_sku_id INTEGER NOT NULL, purchase_snapshot TEXT NOT NULL,
		  CONSTRAINT fk_order_plan FOREIGN KEY(plan_id) REFERENCES plans(id) ON DELETE RESTRICT,
		  CONSTRAINT fk_orders_plan_sku FOREIGN KEY(plan_sku_id) REFERENCES plan_skus(id) ON DELETE RESTRICT)`,
		`CREATE TABLE payment_events(id INTEGER PRIMARY KEY, order_id INTEGER REFERENCES orders(id) ON DELETE CASCADE)`,
		`INSERT INTO plans VALUES (2)`,
		`INSERT INTO plan_skus VALUES (3)`,
		`INSERT INTO orders VALUES (1, 2, 3, '{"version":1}')`,
		`INSERT INTO payment_events VALUES (1, 1)`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := reconcileOrderCatalogHistorySchema(db); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{`DELETE FROM plans WHERE id = 2`, `DELETE FROM plan_skus WHERE id = 3`} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.Raw(`SELECT COUNT(*) FROM orders JOIN payment_events ON payment_events.order_id = orders.id
		WHERE orders.id = 1 AND plan_id = 2 AND plan_sku_id = 3 AND purchase_snapshot = '{"version":1}'`).Scan(&count).Error; err != nil || count != 1 {
		t.Fatal("migration changed the original order or payment record", count, err)
	}
}
