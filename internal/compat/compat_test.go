package compat

// compat_test.go — 七面快照的确定性契约 + Diff 判级规则 + roster 完整性守卫。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestDiff_BreakingRules 判级规则表：removed/changed → Breaking；added → 非。
//
// 命令的参数是一个例外，按参数集合细分：只新增参数不是 Breaking（承诺表对命令面是
// 「只增不删不改名」）；删除了参数才是。这里两种情况各放一条命令。
func TestDiff_BreakingRules(t *testing.T) {
	base := &Snapshot{
		Commands: []CommandSurface{
			{Path: "forge old", Flags: []string{"a"}},
			{Path: "forge trimmed", Flags: []string{"a", "b"}},
		},
		Checks:    []string{"a", "b"},
		Escapes:   []string{"FORGE_X"},
		Payload:   []PayloadItem{{Tree: "canonical", Name: "s1", Hash: "h1"}},
		Schemas:   map[string][]string{"Entry": {"check", "detail"}},
		Blockings: []BlockingSite{{File: "internal/x.go", Count: 1}},
	}
	cur := &Snapshot{
		Commands: []CommandSurface{
			{Path: "forge old", Flags: []string{"a", "b"}},     // 只新增 flag → changed 非 Breaking
			{Path: "forge trimmed", Flags: []string{"a", "c"}}, // 删除 b（同时新增 c）→ changed+Breaking
			{Path: "forge new"}, // added 非 Breaking
		},
		Checks:    []string{"b", "c"},
		Escapes:   []string{"FORGE_X2"},
		Payload:   []PayloadItem{{Tree: "canonical", Name: "s1", Hash: "h2"}},
		Schemas:   map[string][]string{"Entry": {"check", "extra"}},
		Blockings: []BlockingSite{{File: "internal/x.go", Count: 3}},
	}
	changes := Diff(base, cur)
	byItem := map[string]Change{}
	for _, c := range changes {
		byItem[c.Surface+"/"+c.Item] = c
	}
	// 破坏面逐项断言：删除参数、删除检查名、删除逃生舱、删除结构字段。
	for _, w := range []string{
		"commands|forge trimmed（flags 变更：删除 b，新增 c）",
		"checks|a",
		"escapes|FORGE_X",
		"schemas|Entry.detail",
	} {
		parts := strings.SplitN(w, "|", 2)
		c, ok := byItem[parts[0]+"/"+parts[1]]
		if !ok || !c.Breaking {
			t.Fatalf("缺破坏性变更 %s: %+v", w, byItem)
		}
	}
	// 只新增参数：是变更，但不是破坏性的，并且写明新增了哪个参数。
	if c, ok := byItem["commands/forge old（flags 变更：新增 b）"]; !ok || c.Breaking {
		t.Fatalf("只新增参数应判为非破坏性变更: %+v", byItem)
	}
	gotBreaking := 0
	for _, c := range changes {
		if c.Breaking {
			gotBreaking++
		}
	}
	if gotBreaking != 4 {
		t.Fatalf("破坏性变更应 4 项，实际 %d：%+v", gotBreaking, changes)
	}
	if BreakingCount(changes) != gotBreaking {
		t.Fatal("BreakingCount 不一致")
	}
}

// TestScanBlockings 在临时树上验证阻断位点扫描：AST 只认真正的阻断构造——
// GateBlocked / BlockedErrorf 调用、对已有条目的 Level 赋 checklog.LevelBlocked；
// 注释、函数定义、与 GateBlocked 成对记录用的 Level: checklog.LevelBlocked 不算；
// _test.go 豁免；输出确定性排序。
func TestScanBlockings(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := "package demo\n\n" +
		"import (\n" +
		"\t\"example/checklog\"\n" +
		"\t\"example/taskpipeline\"\n" +
		")\n\n" +
		"// GateBlocked( 出现在注释里不算位点。\n" +
		"func GateBlocked(format string, args ...any) error { return nil }\n\n" +
		"func BlockedErrorf(format string, args ...any) error { return nil }\n\n" +
		"func check(e *checklog.Entry, level *checklog.Level) error {\n" +
		"\t_ = GateBlocked(\"bare\")\n" +
		"\t_ = taskpipeline.GateBlocked(\"qualified\")\n" +
		"\t_ = taskpipeline.BlockedErrorf(\"k\")\n" +
		"\te.Level = checklog.LevelBlocked\n" +
		"\tlvl := checklog.LevelBlocked // 局部变量，不是条目 Level：不算\n" +
		"\t_ = lvl\n" +
		"\t*level = checklog.LevelBlocked // 非 Level 字段：不算\n" +
		"\treturn nil\n" +
		"}\n\n" +
		"func record() checklog.Entry {\n" +
		"\treturn checklog.Entry{Level: checklog.LevelBlocked} // 与 GateBlocked 成对的记录：不算\n" +
		"}\n\n" +
		"func derive() checklog.Level {\n" +
		"\treturn checklog.LevelBlocked // 返回值不是阻断位点：不算\n" +
		"}\n"
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(srcA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.go"), []byte("package demo\n\nvar z = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "c_test.go"), []byte("package demo\n\nfunc TestX() { _ = GateBlocked(\"t\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcD := "package demo\n\nimport \"example/taskpipeline\"\n\nfunc d() error { return taskpipeline.GateBlocked(\"d\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "d.go"), []byte(srcD), 0o644); err != nil {
		t.Fatal(err)
	}
	sites, err := scanBlockings(root)
	if err != nil {
		t.Fatal(err)
	}
	// a.go：裸 GateBlocked×1 + taskpipeline.GateBlocked×1 + taskpipeline.BlockedErrorf×1 +
	// e.Level 赋值×1 = 4；注释/函数定义/composite literal/局部变量/返回值/非 Level 字段不算。
	// d.go：1 处；按文件路径排序。
	if len(sites) != 2 || sites[0].File != "internal/demo/a.go" || sites[0].Count != 4 ||
		sites[1].File != "internal/demo/d.go" || sites[1].Count != 1 {
		t.Fatalf("扫描不符（应只认真正的阻断构造，_test 豁免，按文件排序）: %+v", sites)
	}
}

// 源文件语法错误时不能静默跳过（否则该文件的阻断位点会从快照里消失而无信号）。
func TestScanBlockings_ParseErrorIsVisible(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package demo\n\nfunc broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanBlockings(root); err == nil {
		t.Fatal("语法错误的源文件应报错（fail-visible），不能静默跳过")
	}
}

// rosterExtraSources 登记 EscapeEnvs 中常量不在 taskpipeline 扫描面的条目
// (env → 所在源文件)。守卫不放松:文件必须存在且字面量在场——搬家/改名/
// 删除都会红。新增条目须带一句所在层的理由。
var rosterExtraSources = map[string]string{}

// TestEscapeRosterComplete 守卫（对抗审查 should-fix：原注释宣称源对照而实际
// 只查非空——执法点虚设）：源扫描 taskpipeline 里 escapeDisabled 使用的
// *DisableEnv 常量与 EscapeEnvs 双向对齐。
func TestEscapeRosterComplete(t *testing.T) {
	if len(EscapeEnvs) == 0 {
		t.Fatal("逃生舱 roster 不应为空")
	}
	// 源扫描：taskpipeline 各文件里 `xxxDisableEnv = "FORGE_..."` 常量。
	srcDir := filepath.Join("..", "taskpipeline")
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("读 taskpipeline 源目录失败（守卫需在仓内运行）: %v", err)
	}
	// 匹配任意 "FORGE_*" 字符串常量声明（DisableEnv 后缀与 envXxx 两种命名
	// 形态都命中；常量声明用双引号，hook 脚本嵌 Bash 字符串另有反引号形态——
	// 双形态都命中）；已知非逃生舱的 env（阈值调节）显式排除。
	re := regexp.MustCompile("[\"`](FORGE_[A-Z_]+)[\"`]")
	nonEscape := map[string]bool{
		// 非逃生舱类 env（白名单——命中源扫描但不属"gate-bypass 逃生舱"语义）：
		"FORGE_RECURRENT_THRESHOLD": true, // 阈值调节（recurrent-harden 强度）
		"FORGE_CONVENTIONS_LINT":    true, // 功能开关（conventions lint 启停）
		"FORGE_TOOL_NAME":           true, // hook 协议字段（hook stdin 传值，非用户 env）
		"FORGE_FILE_PATH":           true, // hook 协议字段（同上）
		"FORGE_COMMAND":             true, // hook 协议字段（同上）
		"FORGE_CONTENT":             true, // hook 协议字段（同上）
		"FORGE_OLD_STRING":          true, // hook 协议字段（同上）
		"FORGE_NEW_STRING":          true, // hook 协议字段（同上）
		"FORGE_SESSION_ID":          true, // 会话标识（hook 传值）
		"FORGE_ATTRIBUTION":         true, // 归属通道选择（非 gate-bypass）
		"FORGE_LOG_RETENTION_DAYS":  true, // 日志保留期参数
		"FORGE_TEST_TIMEOUT":        true, // 测试参数
	}
	inSrc := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(string(body), -1) {
			inSrc[m[1]] = true
		}
	}
	if len(inSrc) == 0 {
		t.Fatal("源扫描零命中——守卫正则可能失配（检查常量命名形态）")
	}
	roster := map[string]bool{}
	for _, e := range EscapeEnvs {
		roster[e] = true
	}
	for env := range inSrc {
		if nonEscape[env] {
			continue
		}
		if !roster[env] {
			t.Errorf("taskpipeline 源里的逃生舱 %s 不在 compat.EscapeEnvs roster——新增逃生舱必须同步 roster（快照面 3）", env)
		}
	}
	for env := range roster {
		if inSrc[env] {
			continue
		}
		// rosterExtraSources:常量不在 taskpipeline 扫描面的逃生舱的显式登记
		// (env → 所在源文件)。守卫不放松:文件必须存在**且**字面量在场——
		// 搬家/改名/删除都会红(escape-hatch-hardening P1:FORGE_TASK_DRIFT 在
		// hookdispatch,FORGE_TASK_VERIFY_STOP 在 bash embed 字符串)。
		if f, ok := rosterExtraSources[env]; ok {
			if body, err := os.ReadFile(f); err == nil && strings.Contains(string(body), env) {
				continue
			}
			t.Errorf("roster 条目 %s 登记的外部源 %s 缺失或不再包含该字面量（逃生舱搬家/改名?同步登记）", env, f)
			continue
		}
		t.Errorf("roster 里的 %s 在 taskpipeline 源中无对应常量（逃生舱已删除？同步 roster）", env)
	}
	sorted := append([]string(nil), EscapeEnvs...)
	sort.Strings(sorted)
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			t.Fatalf("roster 重复项: %s", sorted[i])
		}
	}
}

// TestAllCheckNamesSorted roster 排序非空 + 源对照（types.go 常量与显式清单
// 双向对齐——对抗审查 should-fix：原注释宣称守卫而未实现）。
func TestAllCheckNamesSorted(t *testing.T) {
	names := AllCheckNames()
	// 下界贴住当前清单（core-only 清掉 18 个历史名后为 22 条）：再减说明有人
	// 又删了检查名，必须同时读一遍这里有意的删除——不然守卫会随清单一起缩水。
	if len(names) < 22 {
		t.Fatalf("roster 异常小: %d（core-only 后应为 22 条，删名需同步本条下界并说明）", len(names))
	}
	// 源对照：checklog/types.go 里 `CheckXxx CheckName = "y"` 声明集（复审
	// 发现原实现读 internal/compat/types.go（不存在）+ 正则双重转义，双
	// fail-open 静默虚设——修正为正确路径与双引号形态）。
	body, err := os.ReadFile(filepath.Join("..", "checklog", "types.go"))
	if err == nil {
		re := regexp.MustCompile("Check\\w+\\s+CheckName\\s*=\\s*\"([\\w-]+)\"")
		declared := map[string]bool{}
		for _, m := range re.FindAllStringSubmatch(string(body), -1) {
			declared[m[1]] = true
		}
		listed := map[string]bool{}
		for _, n := range names {
			listed[n] = true
		}
		for c := range declared {
			if !listed[c] {
				t.Errorf("types.go 声明的 %s 不在 AllCheckNames 清单——同步 escape.go 的 allCheckNames", c)
			}
		}
		for c := range listed {
			if !declared[c] {
				t.Errorf("清单里的 %s 在 types.go 无声明（已删除？同步清单）", c)
			}
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Fatal("roster 未排序")
	}
	for _, n := range names {
		if strings.Contains(n, " ") {
			t.Fatalf("CheckName 含空格: %q", n)
		}
	}
}

// TestDiff_FlagChangesDistinguishAddedFromRemoved 钉住命令参数变化的判级：兼容性承诺
// （docs/design/compat-commitments.md）对命令面是「只增不删不改名」，删除或改名须走预告
// 流程。所以只新增参数不是破坏性变更；删除参数才是。
//
// 此前 Diff 把一条命令的全部参数名拼成一个字符串比较，只要不同就判为破坏性，
// 新增一个参数和删除一个参数的结果相同。
func TestDiff_FlagChangesDistinguishAddedFromRemoved(t *testing.T) {
	cases := []struct {
		name        string
		base, cur   []string
		kind        string
		breaking    bool
		wantMention string
	}{
		{"只新增参数", []string{"a"}, []string{"a", "b"}, "changed", false, "b"},
		{"只删除参数", []string{"a", "b"}, []string{"a"}, "changed", true, "b"},
		{"既新增又删除", []string{"a", "b"}, []string{"a", "c"}, "changed", true, "b"},
		{"参数集合相同", []string{"a", "b"}, []string{"b", "a"}, "", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			changes := Diff(
				&Snapshot{Commands: []CommandSurface{{Path: "forge x", Flags: c.base}}},
				&Snapshot{Commands: []CommandSurface{{Path: "forge x", Flags: c.cur}}},
			)
			if c.kind == "" {
				if len(changes) != 0 {
					t.Fatalf("参数集合没有变化时不应产生变更项, got %+v", changes)
				}
				return
			}
			if len(changes) != 1 {
				t.Fatalf("应恰好产生一项变更, got %+v", changes)
			}
			got := changes[0]
			if got.Surface != "commands" || got.Kind != c.kind {
				t.Fatalf("应为 commands/%s, got %s/%s", c.kind, got.Surface, got.Kind)
			}
			if got.Breaking != c.breaking {
				t.Fatalf("破坏性应为 %v, got %v（%s）", c.breaking, got.Breaking, got.Item)
			}
			if !strings.Contains(got.Item, c.wantMention) {
				t.Fatalf("变更项应写明涉及的参数 %q, got %q", c.wantMention, got.Item)
			}
		})
	}
}
