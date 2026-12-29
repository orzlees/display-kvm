package update

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStateReadGuardAST 静态扫描 internal/cmd/desktop 全部生产源码，
// 仅精确放行 internal/update/store_{unix,windows,unsupported}.go，禁止其他代码裸读 update-state.json。
func TestStateReadGuardAST(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	allowedRel := map[string]bool{
		"internal/update/store_unix.go":        true,
		"internal/update/store_windows.go":     true,
		"internal/update/store_unsupported.go": true,
	}
	var violations []string
	for _, relRoot := range []string{"internal", "cmd", "desktop"} {
		root := filepath.Join(repoRoot, relRoot)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == "node_modules" || name == ".git" || name == "dist" || name == "frontend" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			relPath, relErr := filepath.Rel(repoRoot, p)
			if relErr != nil {
				return relErr
			}
			if allowedRel[filepath.ToSlash(relPath)] {
				return nil
			}
			src, rErr := os.ReadFile(p)
			if rErr == nil {
				violations = append(violations, scanStateReadViolations(filepath.ToSlash(relPath), src)...)
			}
			return rErr
		})
		if err != nil {
			t.Fatalf("扫描 %s 失败: %v", root, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("检测到绕过 ReadStateSnapshot 的裸文件读取:\n- %s", strings.Join(violations, "\n- "))
	}
}

func TestStateReadGuardSelfCheck(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"直接字面量", `package p; import "os"; func f() { _, _ = os.ReadFile("/tmp/update-state.json") }`},
		{"StateFileName拼接", `package p; import ("os"; "path/filepath"; "update"); func f(d string) { _, _ = os.Open(filepath.Join(d, update.StateFileName)) }`},
		{"StateFilePath短赋值", `package p; import ("os"; "update"); func f(d string) { p := update.StateFilePath(d); _, _ = os.ReadFile(p) }`},
		{"var声明绑定", `package p; import ("os"; "update"); func f(d string) { var p = update.StateFilePath(d); _, _ = os.ReadFile(p) }`},
		{"const声明绑定", `package p; import ("os"; "path/filepath"); const f = "update-state.json"; func g(d string) { _, _ = os.Open(filepath.Join(d, f)) }`},
		{"多跳赋值传播", `package p; import ("os"; "path/filepath"); const f = "update-state.json"; func g(d string) { var a = filepath.Join(d, f); b := a; c := b; _, _ = os.ReadFile(c) }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(scanStateReadViolations("synthetic.go", []byte(tc.src))) == 0 {
				t.Fatalf("AST 守卫未能拦截 %s", tc.name)
			}
		})
	}
}

func scanStateReadViolations(filename string, src []byte) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return []string{filename + ": 解析失败: " + err.Error()}
	}
	tainted := collectTaintedStateIdents(file)
	var violations []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "os" || (sel.Sel.Name != "Open" && sel.Sel.Name != "ReadFile" && sel.Sel.Name != "OpenFile") {
			return true
		}
		for _, arg := range call.Args {
			if exprMentionsStateFile(arg, tainted) {
				violations = append(violations, fset.Position(call.Pos()).String()+": 禁止直接调用 os."+sel.Sel.Name+" 读取 update-state.json")
				break
			}
		}
		return true
	})
	return violations
}

func collectTaintedStateIdents(file *ast.File) map[string]bool {
	tainted := map[string]bool{}
	for changed := true; changed; {
		changed = false
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i < len(node.Lhs) && exprMentionsStateFile(rhs, tainted) {
						if id, ok := node.Lhs[i].(*ast.Ident); ok && !tainted[id.Name] {
							tainted[id.Name], changed = true, true
						}
					}
				}
			case *ast.ValueSpec:
				for i, val := range node.Values {
					if i < len(node.Names) && exprMentionsStateFile(val, tainted) {
						if name := node.Names[i].Name; !tainted[name] {
							tainted[name], changed = true, true
						}
					}
				}
			}
			return true
		})
	}
	return tainted
}

func exprMentionsStateFile(expr ast.Expr, tainted map[string]bool) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.BasicLit:
			found = found || strings.Contains(v.Value, StateFileName)
		case *ast.Ident:
			found = found || v.Name == "StateFileName" || v.Name == "StateFilePath" || tainted[v.Name]
		}
		return !found
	})
	return found
}
