package compat

// scan.go — 阻断位点源扫描与 schema 种子接缝（mechanism-hardening P1-1 的
// 面 5/6 支撑）。种子接缝经函数变量注入，防 compat import taskpipeline/
// toolusage 的依赖环。

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// scanBlockings 扫 internal/ 下 Go 源（非测试）的阻断位点，返回 file→count
// 排序列表。确定性：目录遍历排序 + AST 遍历序。
//
// 只认真正的阻断构造（AST，不是按行正则）：
//   - 调用 GateBlocked(...) 或 BlockedErrorf(...)——后者是 CLI 层直接返回
//     error 的阻断统一入口（task complete / 先失败证明检查 / task start 拒绝）；
//   - 把 checklog.LevelBlocked 赋给已有条目 Level 的拒绝分支（如 bundle 导入
//     拒绝）。与 GateBlocked 成对记录用的 `Level: checklog.LevelBlocked`
//     复合字面量字段不算——那只是同一处阻断的审计行，不重复计数。
//
// 注释、函数定义、LevelBlocked 的其它用法（DeriveLevel 的返回值、局部变量等）不算；
// 调用按包限定（taskpipeline.GateBlocked / taskpipeline.BlockedErrorf）或包内裸调用
// 识别，赋值要求左侧是条目的 Level 字段、右侧是 checklog.LevelBlocked。
// 源文件解析失败会返回 error（fail-visible：否则它的阻断位点会从快照里消失而无信号）。
// 边界：返回 Passed: false 结果或其它普通 error 的阻断不在这三类写法里，
// hook 脚本里的阻断也不可见。
func scanBlockings(root string) ([]BlockingSite, error) {
	var out []BlockingSite
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // best-effort：单目录读失败跳过（快照面刻意的容错边界）
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			// fail-visible：语法错误的文件若静默跳过，它的阻断位点会从快照里消失而无信号。
			return fmt.Errorf("解析 %s 失败（blockings 面无法计数）: %w", filepath.ToSlash(path), perr)
		}
		count := 0
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if isBlockingCall(x.Fun) {
					count++
				}
			case *ast.AssignStmt:
				for i, r := range x.Rhs {
					if isChecklogLevelBlocked(r) && i < len(x.Lhs) && lhsEndsWithLevel(x.Lhs[i]) {
						count++
					}
				}
			}
			return true
		})
		if count > 0 {
			rel, rerr := filepath.Rel(root, path)
			if rerr != nil {
				rel = path
			}
			out = append(out, BlockingSite{File: filepath.ToSlash(rel), Count: count})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

// isBlockingCall 报告被调表达式是否是阻断构造的调用：包内裸调用 GateBlocked /
// BlockedErrorf，或 taskpipeline.GateBlocked / taskpipeline.BlockedErrorf。
func isBlockingCall(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "GateBlocked" || f.Name == "BlockedErrorf"
	case *ast.SelectorExpr:
		id, ok := f.X.(*ast.Ident)
		return ok && id.Name == "taskpipeline" && (f.Sel.Name == "GateBlocked" || f.Sel.Name == "BlockedErrorf")
	}
	return false
}

// isChecklogLevelBlocked 报告表达式是否是 checklog.LevelBlocked。
func isChecklogLevelBlocked(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "LevelBlocked" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "checklog"
}

// lhsEndsWithLevel 报告赋值左侧是否指向条目的 Level 字段（e.Level 或裸 Level）。
func lhsEndsWithLevel(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "Level"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Level"
	}
	return false
}

// schema 种子接缝（函数变量——cli 侧注入真实现，防 compat import
// taskpipeline/toolusage 的依赖扩张；未注入时返回 nil 使对应 schema 面为空——
// compat 包测试钉注入完成，cli 测试钉非 nil）。
var (
	// SeedTaskStateForSchema 返回全填充 TaskState（键集合提取用）。
	SeedTaskStateForSchema = func() any { return nil }
	// SeedToolCallForSchema 返回全填充 ToolCall。
	SeedToolCallForSchema = func() any { return nil }
)

// scanBridges 读 plugins/*/contract.json（外部桥契约，compat-bridge-face.md）
// 组装第七面。契约文件缺失 → 空面（与 payload 面同款容错：不是所有检出都有
// 插件目录）；文件存在但损坏 → error（fail-visible——契约是已提交工件，静默
// 空面会掩盖漂移）。确定性：桥按名排序；事件保持契约文件内的声明序（waterfall
// 顺序是语义的一部分，不重排）。
func scanBridges(root string) ([]BridgeContract, error) {
	matches, err := filepath.Glob(filepath.Join(root, "plugins", "*", "contract.json"))
	if err != nil {
		return nil, err
	}
	var out []BridgeContract
	for _, path := range matches {
		body, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var bc BridgeContract
		if err := json.Unmarshal(body, &bc); err != nil {
			return nil, fmt.Errorf("桥契约 %s 解析失败: %w", filepath.ToSlash(path), err)
		}
		if bc.Bridge == "" {
			return nil, fmt.Errorf("桥契约 %s 缺少 bridge 字段", filepath.ToSlash(path))
		}
		out = append(out, bc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bridge < out[j].Bridge })
	return out, nil
}
