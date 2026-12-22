package handler

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zerodenet/zboard/backend/internal/datastore"
	"gorm.io/gorm"
)

// Only cache the migrated database before any test users or handlers exist.
// VACUUM INTO includes committed WAL content without sharing a live database.
var emptyHandlerSchema = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "zboard-handler-schema-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	db, err := datastore.OpenWithDriver(datastore.DriverSQLite, filepath.Join(dir, "source.db"))
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	if err := datastore.RunMigrations(db); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "empty.db")
	if err := db.Exec("VACUUM INTO ?", path).Error; err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func newHandlerSQLiteFixture(t testing.TB) (*gorm.DB, string) {
	t.Helper()
	image, err := emptyHandlerSchema()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "handler.db")
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := datastore.OpenWithDriver(datastore.DriverSQLite, path)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return db, path
}

func TestHandlerSQLiteFixturesIsolateSchemaAndRows(t *testing.T) {
	first, _ := newHandlerSQLiteFixture(t)
	if err := first.Exec("CREATE TABLE fixture_probe (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	if err := first.Exec("DELETE FROM schema_migrations").Error; err != nil {
		t.Fatal(err)
	}
	second, _ := newHandlerSQLiteFixture(t)
	if second.Migrator().HasTable("fixture_probe") {
		t.Fatal("schema change leaked into the next fixture")
	}
	var count int64
	if err := second.Table("schema_migrations").Count(&count).Error; err != nil || count == 0 {
		t.Fatalf("expected a migrated database with its own migration history, got %d records, err=%v", count, err)
	}
}
