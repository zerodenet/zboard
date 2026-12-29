package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarketplaceHasNoPublisherOrProductBranches(t *testing.T) {
	files, err := filepath.Glob("../internal/plugins/market*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("missing marketplace sources", err)
	}
	files = append(files, "../internal/plugins/registry.go")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(node ast.Node) bool {
			test, ok := node.(*ast.BinaryExpr)
			if !ok || (test.Op != token.EQL && test.Op != token.NEQ) {
				return true
			}
			check := func(field, value ast.Expr) {
				selected, ok := field.(*ast.SelectorExpr)
				literal, isLiteral := value.(*ast.BasicLit)
				if !ok || !isLiteral || literal.Kind != token.STRING || len(literal.Value) <= 2 {
					return
				}
				switch selected.Sel.Name {
				case "ID", "ProductID", "PackageID", "Publisher", "Repository", "PublicKey", "Name":
					t.Errorf("%s compares %s to a fixed value, use registered identity and declared capabilities", file, selected.Sel.Name)
				}
			}
			check(test.X, test.Y)
			check(test.Y, test.X)
			return true
		})
	}
}
