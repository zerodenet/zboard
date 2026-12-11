package datastore_test

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/zerodenet/zboard/backend/internal/datastore"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type datastoreMySQLTemplateTable struct {
	Name    string
	DDL     string
	Columns []string
	Rows    [][]any
}

type datastoreMySQLTemplate struct {
	Tables []datastoreMySQLTemplateTable
}

type datastoreMySQLTemplateEntry struct {
	once     sync.Once
	template *datastoreMySQLTemplate
	err      error
}

var datastoreMySQLTemplates struct {
	sync.Mutex
	entries map[[32]byte]*datastoreMySQLTemplateEntry
}

func migratedHourlyMySQLFixture(t testing.TB) (*gorm.DB, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("ZBOARD_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ZBOARD_TEST_MYSQL_DSN to a disposable MySQL server with binlog ON and function trust OFF")
	}
	tpl, err := loadDatastoreMySQLTemplate(dsn)
	if err != nil {
		t.Fatalf("build datastore MySQL schema template: %v", err)
	}
	db, root := hourlyMySQLFixture(t)
	if err := tpl.install(db); err != nil {
		t.Fatalf("install datastore MySQL schema template: %v", err)
	}
	return db, root
}

func loadDatastoreMySQLTemplate(dsn string) (*datastoreMySQLTemplate, error) {
	key := sha256.Sum256([]byte(dsn))
	datastoreMySQLTemplates.Lock()
	if datastoreMySQLTemplates.entries == nil {
		datastoreMySQLTemplates.entries = map[[32]byte]*datastoreMySQLTemplateEntry{}
	}
	entry := datastoreMySQLTemplates.entries[key]
	if entry == nil {
		entry = &datastoreMySQLTemplateEntry{}
		datastoreMySQLTemplates.entries[key] = entry
	}
	datastoreMySQLTemplates.Unlock()
	entry.once.Do(func() {
		entry.template, entry.err = buildDatastoreMySQLTemplate(dsn)
	})
	return entry.template, entry.err
}

func buildDatastoreMySQLTemplate(dsn string) (tpl *datastoreMySQLTemplate, err error) {
	cfg, err := mysqlconfig.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	cfg.DBName, cfg.ParseTime, cfg.Loc = "", true, time.UTC
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, 30*time.Second, 30*time.Second
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, admin.Close()) }()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	schema, user := "zboard_tpl_"+suffix, "zt_"+suffix[:24]
	for _, stmt := range []string{
		"CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4",
		"CREATE USER '" + user + "'@'%' IDENTIFIED BY 'template-test-password'",
		"GRANT ALL ON `" + schema + "`.* TO '" + user + "'@'%'",
	} {
		if _, execErr := admin.Exec(stmt); execErr != nil {
			return nil, execErr
		}
	}
	defer func() {
		_, dropDBErr := admin.Exec("DROP DATABASE `" + schema + "`")
		_, dropUserErr := admin.Exec("DROP USER '" + user + "'@'%'")
		err = errors.Join(err, dropDBErr, dropUserErr)
		if err != nil {
			tpl = nil
		}
	}()

	cfg.DBName, cfg.User, cfg.Passwd = schema, user, "template-test-password"
	db, err := datastore.Open(cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, pool.Close()) }()
	db.Logger = logger.Discard

	if err := datastore.RunMigrations(db); err != nil {
		return nil, err
	}
	return captureDatastoreMySQLTemplate(db)
}

func quoteMySQLIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func captureDatastoreMySQLTemplate(db *gorm.DB) (*datastoreMySQLTemplate, error) {
	tableRows, err := db.Raw("SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_TYPE='BASE TABLE' ORDER BY TABLE_NAME").Rows()
	if err != nil {
		return nil, err
	}
	parents := map[string]map[string]bool{}
	for tableRows.Next() {
		var name string
		if err = tableRows.Scan(&name); err != nil {
			break
		}
		parents[name] = map[string]bool{}
	}
	if err = errors.Join(err, tableRows.Err(), tableRows.Close()); err != nil {
		return nil, err
	}

	fkRows, err := db.Raw("SELECT TABLE_NAME, REFERENCED_TABLE_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=DATABASE() AND REFERENCED_TABLE_NAME IS NOT NULL").Rows()
	if err != nil {
		return nil, err
	}
	for fkRows.Next() {
		var child, parent string
		if err = fkRows.Scan(&child, &parent); err != nil {
			break
		}
		if child != parent && parents[child] != nil && parents[parent] != nil {
			parents[child][parent] = true
		}
	}
	if err = errors.Join(err, fkRows.Err(), fkRows.Close()); err != nil {
		return nil, err
	}

	order, err := topologicalTableOrder(parents)
	if err != nil {
		return nil, err
	}

	tpl := &datastoreMySQLTemplate{Tables: make([]datastoreMySQLTemplateTable, 0, len(order))}
	for _, name := range order {
		ddlRows, e := db.Raw("SHOW CREATE TABLE " + quoteMySQLIdent(name)).Rows()
		if e != nil {
			return nil, e
		}
		var returned, ddl string
		if ddlRows.Next() {
			e = ddlRows.Scan(&returned, &ddl)
		} else {
			e = fmt.Errorf("missing SHOW CREATE TABLE for %s", name)
		}
		if e = errors.Join(e, ddlRows.Err(), ddlRows.Close()); e != nil {
			return nil, e
		}

		cols, seedRows, e := captureTableSeedRows(db, name)
		if e != nil {
			return nil, e
		}
		tpl.Tables = append(tpl.Tables, datastoreMySQLTemplateTable{
			Name:    name,
			DDL:     ddl,
			Columns: cols,
			Rows:    seedRows,
		})
	}
	return tpl, nil
}

func topologicalTableOrder(parents map[string]map[string]bool) ([]string, error) {
	pending := make(map[string]map[string]bool, len(parents))
	for table, deps := range parents {
		pending[table] = deps
	}
	order := make([]string, 0, len(parents))
	for len(pending) > 0 {
		var ready []string
		for table, deps := range pending {
			blocked := false
			for parent := range deps {
				if _, ok := pending[parent]; ok {
					blocked = true
					break
				}
			}
			if !blocked {
				ready = append(ready, table)
			}
		}
		if len(ready) == 0 {
			return nil, errors.New("datastore MySQL template detected a foreign-key cycle")
		}
		sort.Strings(ready)
		for _, table := range ready {
			order = append(order, table)
			delete(pending, table)
		}
	}
	return order, nil
}

func captureTableSeedRows(db *gorm.DB, table string) ([]string, [][]any, error) {
	colRows, err := db.Raw("SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND EXTRA NOT LIKE '%GENERATED%' ORDER BY ORDINAL_POSITION", table).Rows()
	if err != nil {
		return nil, nil, err
	}
	var cols []string
	for colRows.Next() {
		var col string
		if err = colRows.Scan(&col); err != nil {
			break
		}
		cols = append(cols, col)
	}
	if err = errors.Join(err, colRows.Err(), colRows.Close()); err != nil {
		return nil, nil, err
	}
	if len(cols) == 0 {
		return nil, nil, nil
	}

	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = quoteMySQLIdent(c)
	}
	rows, err := db.Raw("SELECT " + strings.Join(quotedCols, ",") + " FROM " + quoteMySQLIdent(table)).Rows()
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return nil, nil, err
	}
	var data [][]any
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		for i, value := range values {
			if raw, ok := value.([]byte); ok {
				kind := strings.ToUpper(colTypes[i].DatabaseTypeName())
				if strings.Contains(kind, "BLOB") || kind == "BINARY" || kind == "VARBINARY" || kind == "BIT" {
					values[i] = append([]byte(nil), raw...)
				} else {
					values[i] = string(raw)
				}
			}
		}
		data = append(data, values)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	return cols, data, nil
}

func (tpl *datastoreMySQLTemplate) install(db *gorm.DB) error {
	for _, table := range tpl.Tables {
		if err := db.Exec(table.DDL).Error; err != nil {
			return fmt.Errorf("create table %s: %w", table.Name, err)
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, table := range tpl.Tables {
			if len(table.Rows) == 0 {
				continue
			}
			quoted := make([]string, len(table.Columns))
			marks := make([]string, len(table.Columns))
			for i, col := range table.Columns {
				quoted[i] = quoteMySQLIdent(col)
				marks[i] = "?"
			}
			stmt := "INSERT INTO " + quoteMySQLIdent(table.Name) + " (" + strings.Join(quoted, ",") + ") VALUES (" + strings.Join(marks, ",") + ")"
			for _, row := range table.Rows {
				if err := tx.Exec(stmt, row...).Error; err != nil {
					return fmt.Errorf("restore seed %s: %w", table.Name, err)
				}
			}
		}
		return nil
	})
}
