package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestArchitectureLayerBoundaries 以静态 AST 门禁强制锁死全仓单向分层与并发红线，防止架构腐化回归：
//  1. core/**    严禁反向依赖 syscore/**、sysauth/**、sysuser/**、sysmgr/**；
//  2. syscore/** 严禁反向依赖 sysauth/**、sysuser/**、sysmgr/**；
//  3. core/pnlibs 之外严禁引入或使用 sync.Map（统一使用 core/cache 或 pnlibs.PnObjects）。
func TestArchitectureLayerBoundaries(t *testing.T) {
	const modPrefix = "github.com/pony5551/PnWind/"

	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "frontend" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		rel := filepath.ToSlash(path)
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Errorf("解析 Go 文件失败 %s: %v", rel, parseErr)
			return nil
		}

		// 1. 校验跨层单向 import 边界
		for _, imp := range file.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil || !strings.HasPrefix(impPath, modPrefix) {
				continue
			}
			target := strings.TrimPrefix(impPath, modPrefix)

			if strings.HasPrefix(rel, "core/") {
				if hasAnyPrefix(target, "syscore", "sysauth", "sysuser", "sysmgr") {
					t.Errorf("架构越界：%s 属于内核 core/，严禁反向依赖 %s", rel, impPath)
				}
			}
			if strings.HasPrefix(rel, "syscore/") {
				if hasAnyPrefix(target, "sysauth", "sysuser", "sysmgr") {
					t.Errorf("架构越界：%s 属于支撑层 syscore/，严禁反向依赖业务包 %s", rel, impPath)
				}
			}
		}

		// 2. 校验 core/pnlibs 之外禁用 sync.Map（忽略本测试文件）
		if !strings.HasPrefix(rel, "core/pnlibs/") && rel != "arch_test.go" {
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "sync" && sel.Sel.Name == "Map" {
					pos := fset.Position(sel.Pos())
					t.Errorf("并发红线：%s:%d 在 core/pnlibs 之外使用了 sync.Map", rel, pos.Line)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历代码目录失败: %v", err)
	}
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if s == p || strings.HasPrefix(s, p+"/") {
			return true
		}
	}
	return false
}
