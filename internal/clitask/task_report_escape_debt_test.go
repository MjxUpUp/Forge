package clitask

// 逃生债（交付单未验证面里「这项逃生免掉了哪项验证」的说明行）必须对得上真实写入的
// 逃生记录。此前的映射表与写入方对不上：held-out 的记录写的是 "held-out"，表里的键是
// "heldout"；不在表里的门禁被静默略过；唯一的测试用的是早就没有写入方的 "unused-gate"。
// 这里的用例尽量跑真实写入方，不手抄记录。

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// TestReportEscapeDebt_HeldOut 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
//
// held-out 的逃生记录由真实写入方（CheckHeldoutFresh）写出后，交付单必须说明它免掉了什么。
func TestReportEscapeDebt_HeldOut(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	if err := taskpipeline.SaveHeldout(dir, taskRef, []taskpipeline.AcceptanceCriterion{{Run: "go version"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_HELDOUT", "disable")
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	if ok, reasons := taskpipeline.CheckHeldoutFresh(dir, st); !ok {
		t.Fatalf("逃生打开时 held-out 前置应放行，actual: %v", reasons)
	}
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	text := renderTaskReport(rep)
	// "[held-out×1]" 只出现在逃生债那一行；库存行写的是不带方括号的 held-out×1。
	for _, want := range []string{"逃生债", "[held-out×1]", "held-out 双套件 gap 检测经逃生跳过"} {
		if !strings.Contains(text, want) {
			t.Errorf("held-out 的逃生应在未验证面有说明行，缺 %q:\n%s", want, text)
		}
	}
}

// 不在说明表里的门禁不能被静默略过：给出一条通用说明，验收方仍然看得见有一项逃生
// 没有说明。否则新增一个写入方、忘了登记，它就从交付单的未验证面里消失。
func TestReportEscapeDebt_UnknownGateIsNotSilent(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	row := checklog.EscapeHatchEntry("brand-new-gate", checklog.EscapeReasonOverride, taskRef, "escape-hatch: brand new gate bypassed")
	row.TaskRef = taskRef
	if err := checklog.Record(dir, row); err != nil {
		t.Fatal(err)
	}
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.EscapeDebt) != 1 || !strings.HasPrefix(rep.EscapeDebt[0], "[brand-new-gate×1]") {
		t.Fatalf("没有登记说明的逃生应产一条通用说明行，得到 %q", rep.EscapeDebt)
	}
	if !strings.Contains(rep.EscapeDebt[0], "没有登记说明") {
		t.Errorf("通用说明应写明这项逃生没有登记说明，得到 %q", rep.EscapeDebt[0])
	}
}

// 错树守护的逃生由真实写入方写出（每会话每任务至多一条）。这个守护只在门禁这一层拦
// 「任务锚在另一棵工作树上，却在当前目录过门禁」，不检查文件写到哪里。关掉之后门禁
// 可能在任务锚定的工作树之外通过——交付单要如实说出这一件事，不能说成「写入没有核对」
// （写入拦截那一层早已删除，那样说会让验收方以为有别的检查替它守着）。
func TestReportEscapeDebt_TreeGuard(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	recordTreeGuardEscape(dir, st)

	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Escapes["task-tree-guard"] != 1 {
		t.Fatalf("真实写入方应写出一条 task-tree-guard 的逃生记录，库存 %v", rep.Escapes)
	}
	text := renderTaskReport(rep)
	for _, want := range []string{"[task-tree-guard×1]", "门禁可能在任务锚定的工作树之外通过"} {
		if !strings.Contains(text, want) {
			t.Errorf("错树守护的逃生应在未验证面有说明行，缺 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "写入没有核对") {
		t.Errorf("错树守护不检查文件写到哪里，说明里不能这样写：\n%s", text)
	}
}

// 不产债行的三类逃生：节奏门禁（现行记录与没有结构化门禁名的旧记录）、已经由
// 「先失败证明」一行披露的先失败证明豁免。它们仍然进库存。
func TestReportEscapeDebt_Exempt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		row       func(taskRef string) *checklog.Entry
		inventory string
	}{
		{"工作节奏门禁的现行记录", func(taskRef string) *checklog.Entry {
			row := checklog.EscapeHatchEntry("work-activity", checklog.EscapeReasonOverride, taskRef,
				"escape-hatch: work-activity gate bypassed (per-task override or FORGE_WORK_ACTIVITY=disable)")
			row.TaskRef = taskRef
			return row
		}, "work-activity"},
		{"工作节奏门禁的旧记录，没有结构化门禁名", func(taskRef string) *checklog.Entry {
			return &checklog.Entry{Check: checklog.CheckEscapeHatch, TaskRef: taskRef, Checked: true, Passed: true,
				Detail: "escape-hatch: FORGE_WORK_ACTIVITY=disable (work-activity gate bypassed)"}
		}, "(legacy)"},
		{"先失败证明的豁免", func(taskRef string) *checklog.Entry {
			row := checklog.EscapeHatchEntry(taskpipeline.EscapeGateRedFirst, checklog.EscapeReasonOverride, taskRef,
				"先失败证明已豁免：go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试；理由：旧任务；命令：go test ./...")
			row.TaskRef = taskRef
			return row
		}, taskpipeline.EscapeGateRedFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, taskRef := setupChainTask(t, "")
			if err := checklog.Record(dir, tc.row(taskRef)); err != nil {
				t.Fatal(err)
			}
			st, _ := taskpipeline.LoadTaskState(dir, taskRef)
			// 正常路径：任务确实带着没跑到测试的红记录和豁免设置，「先失败证明」一行会披露
			// 这次豁免。任务重开后的情形（没有红记录）见
			// TestReportEscapeDebt_RedFirstRecordSurvivesReopen，那时要产债行。
			if tc.inventory == taskpipeline.EscapeGateRedFirst {
				st.RedAttempts = []tasktypes.RedAttempt{{Run: "go test ./old", Exit: 1,
					NoTestRan: "go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试", TestRanJudged: true}}
				st.Overrides.RedFirst = "disable"
				st.Overrides.RedFirstReason = "旧任务开工于规则收紧之前"
			}
			rep, err := buildTaskReport(dir, st)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.EscapeDebt) != 0 {
				t.Errorf("这类逃生不产债行，得到 %q", rep.EscapeDebt)
			}
			if rep.Escapes[tc.inventory] != 1 {
				t.Errorf("这类逃生仍应进库存（键 %q），库存 %v", tc.inventory, rep.Escapes)
			}
		})
	}
}

// 说明表的键必须与写入方落在 escape.gate 里的名字逐字一致。这里扫全部非测试源码，把
// 现行写入方的门禁名收集起来逐个对账：新增一个写入方而忘了登记说明，这条测试就红；
// 说明表里留下已经没有写入方的键，也红（门禁删除后应移到 retiredEscapeDebtText）。
//
// forge task wild 的申报记录已用 escape.gate 标准键（不挂任务，只进 checklog 全局流），
// 因此同样被本守卫纳入对账，登记在 escapeNoDebt 里。
func TestEscapeDebtCoversEveryWriter(t *testing.T) {
	written := currentEscapeGateWriters(t)
	if len(written) == 0 {
		t.Fatal("没有扫到任何逃生记录的写入方——扫描规则失效了，这条守护就成了虚设")
	}
	for gate, where := range written {
		_, described := escapeDebtText[gate]
		_, exempt := escapeNoDebt[gate]
		if !described && !exempt {
			t.Errorf("写入方会写门禁 %q 的逃生记录（%s），说明表和豁免表里都没有它", gate, where)
		}
	}
	for gate := range escapeDebtText {
		if _, ok := written[gate]; !ok {
			t.Errorf("说明表里的 %q 没有现行写入方；门禁已删除的应移到 retiredEscapeDebtText", gate)
		}
	}
}

var (
	// 直接构造 Meta：`"escape.gate": "…"`。
	reEscapeGateLiteral = regexp.MustCompile(`"escape\.gate":\s*"([^"]+)"`)
	// 经助手构造，门禁名是字面量：EscapeHatchEntry("…", …)。
	reEscapeEntryLiteral = regexp.MustCompile(`EscapeHatchEntry\(\s*"([^"]+)"`)
	// 经助手构造，门禁名是常量：EscapeHatchEntry(pkg.EscapeGateX, …)。
	reEscapeEntryConst = regexp.MustCompile(`EscapeHatchEntry\(\s*[\w.]*\b(EscapeGate\w+)`)
	// 任何 EscapeHatchEntry( 调用，不看首参的写法：用来核对上面两条有没有漏掉调用点。
	// 不含函数定义本身（func EscapeHatchEntry(…）。
	reEscapeEntryCall = regexp.MustCompile(`EscapeHatchEntry\(`)
	// 函数定义那一行，从调用计数里扣掉。
	reEscapeEntryDef = regexp.MustCompile(`func EscapeHatchEntry\(`)
	// 常量的声明：EscapeGateX = "…"。
	reEscapeGateConst = regexp.MustCompile(`\b(EscapeGate\w+)\s*=\s*"([^"]+)"`)
)

// currentEscapeGateWriters 扫 internal/ 与 cmd/ 下的非测试源码，返回现行写入方会写的
// 门禁名 → 第一处写它的文件（相对仓库根）。
func currentEscapeGateWriters(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..")
	var files []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	bodies := make(map[string]string, len(files))
	consts := map[string]string{}
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		bodies[f] = string(body)
		for _, m := range reEscapeGateConst.FindAllStringSubmatch(bodies[f], -1) {
			consts[m[1]] = m[2]
		}
	}
	gates := map[string]string{}
	add := func(gate, file string) {
		if _, seen := gates[gate]; !seen {
			gates[gate] = file
		}
	}
	for f, body := range bodies {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		for _, m := range reEscapeGateLiteral.FindAllStringSubmatch(body, -1) {
			add(m[1], rel)
		}
		// 每一个 EscapeHatchEntry( 调用点的首参都必须被认出来——字面量，或解析得到的常量。
		// 首参是类型转换、变量等写法时（历史上出现过 string(SomeCheck)），静默跳过会让这个
		// 写入方从对账里消失，守护就成了虚设；所以认不出就报错。
		lit := reEscapeEntryLiteral.FindAllStringSubmatch(body, -1)
		konst := reEscapeEntryConst.FindAllStringSubmatch(body, -1)
		calls := len(reEscapeEntryCall.FindAllString(body, -1)) - len(reEscapeEntryDef.FindAllString(body, -1))
		if calls != len(lit)+len(konst) {
			t.Errorf("%s 有 %d 处 EscapeHatchEntry( 调用，但只有 %d 处认得出首参——请把首参写成字面量或 EscapeGate* 常量", rel, calls, len(lit)+len(konst))
		}
		for _, m := range lit {
			add(m[1], rel)
		}
		for _, m := range konst {
			gate, ok := consts[m[1]]
			if !ok {
				t.Errorf("%s 用常量 %s 写逃生记录，但找不到它的声明", rel, m[1])
				continue
			}
			add(gate, rel)
		}
	}
	return gates
}

// red-first 的逃生记录写进审计记录之后就一直留着，而「先失败证明」那一行是按任务
// 【当前】的状态拼的。任务用同一个名字中止后重开时，新状态里没有红记录，那一行就不会
// 提豁免——如果债行又按门禁名一律略过，这次豁免就从交付单上整个消失了。
//
// TestReportEscapeDebt_RedFirstRecordSurvivesReopen 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestReportEscapeDebt_RedFirstRecordSurvivesReopen(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	// 上一次同名任务留下的豁免记录。文字取自写入方的格式（internal/clitask/task_redfirst.go）。
	row := checklog.EscapeHatchEntry(taskpipeline.EscapeGateRedFirst, checklog.EscapeReasonOverride, taskRef,
		"先失败证明已豁免：go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试；理由：旧任务开工于规则收紧之前；命令：go test ./...")
	row.TaskRef = taskRef
	if err := checklog.Record(dir, row); err != nil {
		t.Fatal(err)
	}
	// 当前任务状态：没有红记录、没有豁免设置（重开后的样子）。
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	text := renderTaskReport(rep)
	if !strings.Contains(text, "red-first×1") {
		t.Fatalf("审计记录里的豁免应至少进库存，得到：\n%s", text)
	}
	if !strings.Contains(text, "逃生债 [red-first×1]") {
		t.Errorf("任务重开后「先失败证明」一行不再提这次豁免，交付单必须用逃生债行披露它，得到：\n%s", text)
	}
	if !strings.Contains(text, "先失败证明已豁免") {
		t.Errorf("披露里应写明是哪一种豁免，得到：\n%s", text)
	}
}

// 披露判断与写入方（taskpipeline.IsExcusedRedAttempt）同一口径：没有命令的记录不会写出
// 审计记录，所以也不能拿它来认定「那一行已经披露过」。
func TestReportEscapeDebt_BlankRunRecordDoesNotCountAsDisclosed(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	row := checklog.EscapeHatchEntry(taskpipeline.EscapeGateRedFirst, checklog.EscapeReasonOverride, taskRef,
		"先失败证明已豁免：命令没有跑完（超时，或命令不存在、无法执行）；理由：旧任务；命令：")
	row.TaskRef = taskRef
	if err := checklog.Record(dir, row); err != nil {
		t.Fatal(err)
	}
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	st.RedAttempts = []tasktypes.RedAttempt{{Run: "  ", Exit: 1,
		NoTestRan: "命令没有跑完（超时，或命令不存在、无法执行）", TestRanJudged: true}}
	st.Overrides.RedFirst = "disable"
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.EscapeDebt) != 1 {
		t.Errorf("没有命令的记录压不掉这条债行，应仍有 1 条债行，得到 %q", rep.EscapeDebt)
	}
}
