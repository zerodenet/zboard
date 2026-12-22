package architecture

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These compatibility paths predate the migration rule. Removing a call must
// also remove its exception. A second use in the same function is a new use.
func TestRuntimeAutoMigrateStaysInExistingDatastorePaths(t *testing.T) {
	remaining := map[string]bool{
		"internal/datastore/sqlite_migrations.go:runSQLiteMigrations":                           true,
		"internal/datastore/shared_proxy_pools_schema.go:reconcileSharedProxyPools":             true,
		"internal/datastore/network_entry_traffic_schema.go:reconcileNetworkEntryTrafficSchema": true,
		"internal/datastore/credential_delivery_schema.go:reconcileCredentialDeliverySchema":    true,
	}
	for _, root := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join("..", root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			// Avoid parsing the entire backend for a single selector.
			src, err := os.ReadFile(path)
			if err != nil || !bytes.Contains(src, []byte("AutoMigrate")) {
				return err
			}
			files := token.NewFileSet()
			file, err := parser.ParseFile(files, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				key := strings.TrimPrefix(filepath.ToSlash(path), "../")
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
					key += ":" + fn.Name.Name
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					selector, ok := n.(*ast.SelectorExpr)
					if !ok || selector.Sel.Name != "AutoMigrate" {
						return true
					}
					if !remaining[key] {
						t.Errorf("%s: add an ordered SQL migration under backend/migrations and test fresh install and upgrade instead of adding runtime AutoMigrate", files.Position(selector.Sel.Pos()))
					}
					delete(remaining, key)
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for key := range remaining {
		t.Errorf("remove obsolete AutoMigrate exception for %s", key)
	}
}
