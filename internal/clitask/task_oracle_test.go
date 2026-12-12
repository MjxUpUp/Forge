package clitask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/forgedata"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
	"github.com/spf13/pflag"
)

// task_oracle_test.go — oracle-pipeline 阶段一的 CLI 面行为钉：accept 补登
// （manual 层 + 去重 + 完成后拒绝）、conventions 兜底接线（登记+实跑全链）、
// task report 组装与渲染、artifact --init-schema 一键接线。

// TestTaskAcceptCmd_RegistersManualTier: `forge task accept` registers criteria
// stamped manual-tier; re-registering the same command dedups to zero with the
// original tier preserved.
//
// TestTaskAcceptCmd_RegistersManualTier：forge task accept 登记的标准盖 manual
// 层；重复登记同命令去重为零新增且原层级保留。
func TestTaskAcceptCmd_RegistersManualTier(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")

	run := func(args ...string) error {
		resetTaskCmdFlags(taskAcceptCmd)
		full := append([]string{"accept"}, args...)
		Root.SetArgs(full)
		Root.SetOut(nil)
		Root.SetErr(nil)
		return Root.Execute()
	}
	out := captureStdout(t, func() {
		if err := run(`echo manual-ok :: manual-ok`); err != nil {
			t.Fatalf(`accept 应成功: %v`, err)
		}
	})
	if !strings.Contains(out, "manual") {
		t.Errorf(`输出应明示 manual 层（如实披露）: %q`, out)
	}
	st, err := taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatalf(`LoadTaskState: %v`, err)
	}
	if len(st.Acceptance) != 1 {
		t.Fatalf(`应登记 1 条，got %d`, len(st.Acceptance))
	}
	if st.Acceptance[0].Source != taskpipeline.AcceptanceSourceManual {
		t.Errorf(`补登应盖 manual 层，got %q`, st.Acceptance[0].Source)
	}
	if st.Acceptance[0].Run != "echo manual-ok" || st.Acceptance[0].Expected != "manual-ok" {
		t.Errorf(`解析应保留 run/expected: %+v`, st.Acceptance[0])
	}

	// 重复登记同命令 → 去重（0 新增），层级不变。
	out2 := captureStdout(t, func() {
		if err := run(`echo manual-ok :: manual-ok`); err != nil {
			t.Fatalf(`重复 accept 不应报错（去重）: %v`, err)
		}
	})
	if !strings.Contains(out2, "0 条新增") {
		t.Errorf(`重复登记应提示 0 新增: %q`, out2)
	}
	st2, _ := taskpipeline.LoadTaskState(dir, taskRef)
	if len(st2.Acceptance) != 1 || st2.Acceptance[0].Source != taskpipeline.AcceptanceSourceManual {
		t.Errorf(`去重后应仍 1 条且 manual 层: %+v`, st2.Acceptance)
	}
}

// TestTaskAcceptCmd_RejectsCompleted: a completed task's exam is final — late
// registration is refused (the exam must be settled before delivery).
//
// TestTaskAcceptCmd_RejectsCompleted：已完成任务的考卷定稿——拒绝事后补登。
func TestTaskAcceptCmd_RejectsCompleted(t *testing.T) {
	_, taskRef := setupChainTask(t, "")
	st, err := taskpipeline.LoadTaskState(filepath.Join(mustWd(t)), taskRef)
	if err != nil {
		t.Fatalf(`LoadTaskState: %v`, err)
	}
	now := time.Now()
	st.CompletedAt = &now
	if err := taskpipeline.SaveTaskState(mustWd(t), st); err != nil {
		t.Fatalf(`SaveTaskState: %v`, err)
	}
	resetTaskCmdFlags(taskAcceptCmd)
	// 已完成任务对活跃任务检测不可见（ActiveTaskState 返回 nil）——补登拒绝分支
	// 经 --ref 显式加载触达。
	Root.SetArgs([]string{"accept", `echo late :: late`, "--ref", taskRef})
	Root.SetOut(nil)
	Root.SetErr(nil)
	err = Root.Execute()
	if err == nil || !strings.Contains(err.Error(), "已完成") {
		t.Fatalf(`已完成任务补登应被拒: %v`, err)
	}
}

// TestTaskComplete_BlockedWhenZeroAcceptance (review P2-6): CLI-level pin of
// the registration gate's BLOCKED copy — the exit guidance (accept/extract/
// conventions) and the escape hatch must both be named, and the refusal keeps
// the task active (verify-acceptance can still register+run).
//
// TestTaskComplete_BlockedWhenZeroAcceptance（审查 P2-6）：CLI 级钉登记门的
// BLOCKED 文案——出口指引（accept/extract/conventions）与逃生舱都要点名，且
// 拒绝保持任务 active（verify-acceptance 仍可登记+实跑）。
func TestTaskComplete_BlockedWhenZeroAcceptance(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	st, err := taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range taskpipeline.DefaultGates() {
		st.RecordGateResult(g.ID, true, "")
	}
	if err := taskpipeline.SaveTaskState(dir, st); err != nil {
		t.Fatal(err)
	}
	var runErr error
	_ = captureStdout(t, func() { runErr = runTaskCompleteAt(dir, st) })
	if runErr == nil {
		t.Fatal(`零验收非 generic 任务 complete 应被登记门拦截`)
	}
	for _, want := range []string{"acceptance registration", "forge task accept", "FORGE_ACCEPTANCE_GATE"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Errorf("BLOCKED 文案缺 %q：\n%v", want, runErr)
		}
	}
	reloaded, _ := taskpipeline.LoadTaskState(dir, taskRef)
	if reloaded.CompletedAt != nil {
		t.Error(`登记门拒绝不得标记完成——任务保持 active 以便补登后重试`)
	}
}

// resetTaskCmdFlags 重置单个子命令的 flag 残留（cobra 同进程多次 Execute）。
// array 类 flag（StringArray/StringSlice）的空默认渲染为 "[]"，Set("[]") 会把
// 字面 "[]" 当元素写入（首 Set 是替换、后续是追加，均非清空）——array flag 必须
// 走 SliceValue.Replace(nil) 真清空（task accept --assert 首次暴露此坑）。
func resetTaskCmdFlags(cmd interface {
	Flags() *pflag.FlagSet
}) {
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		f.Changed = false
		if f.DefValue == "[]" {
			if sv, ok := f.Value.(pflag.SliceValue); ok {
				_ = sv.Replace(nil)
				return
			}
		}
		_ = f.Value.Set(f.DefValue)
	})
}

// mustWd 返回当前工作目录（setupChainTask 已 t.Chdir 到临时项目）。
func mustWd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

// writeConventionsProfile 写最小可用 conventions 档案（version=1）到 DataDir。
func writeConventionsProfile(t *testing.T, dir, lint, testCmd, build string) {
	t.Helper()
	profDir := filepath.Join(forgedata.DataDirFor(dir), "conventions")
	if err := os.MkdirAll(profDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"version":1,"stack":"go","lint":"` + lint + `","test":"` + testCmd + `","build":"` + build + `"}`
	if err := os.WriteFile(filepath.Join(profDir, "profile.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRegisterConventionsDefaults_Wiring: with a profile present, the wiring
// registers exactly the non-empty commands stamped conventions and syncs the
// in-memory copy (so the caller's verify run covers them).
//
// TestRegisterConventionsDefaults_Wiring：有档案时接线恰好登记非空命令（盖
// conventions 层）并同步调用方内存副本（后续实跑覆盖它们）。
func TestRegisterConventionsDefaults_Wiring(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	// go version：可移植的快命令（RunTestCommand 是裸 exec 无 shell，echo 在
	// Windows 不可执行）。
	writeConventionsProfile(t, dir, "", "go version", "")

	st, err := taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatalf(`LoadTaskState: %v`, err)
	}
	added, zeroReason := registerConventionsDefaults(dir, st)
	if len(added) != 1 {
		t.Fatalf(`档案只有 test 命令 → 应登记 1 条，got %d（zeroReason=%q）: %v`, len(added), zeroReason, added)
	}
	if added[0].Source != taskpipeline.AcceptanceSourceConventions {
		t.Errorf(`应盖 conventions 层，got %q`, added[0].Source)
	}
	if len(st.Acceptance) != 1 {
		t.Errorf(`内存副本应同步（后续 VerifyAcceptanceWithVerdicts 实跑它）: %d 条`, len(st.Acceptance))
	}
	disk, _ := taskpipeline.LoadTaskState(dir, taskRef)
	if len(disk.Acceptance) != 1 || disk.Acceptance[0].Source != taskpipeline.AcceptanceSourceConventions {
		t.Errorf(`盘上状态应有 1 条 conventions 层标准: %+v`, disk.Acceptance)
	}
}

// TestVerifyAcceptance_FallbackRuns: zero-acceptance task + conventions profile
// → verify-acceptance auto-registers the fallback suite AND actually runs it
// (passed criteria, deterministic row recorded). End-to-end for the L1 bottom
// rung.
//
// TestVerifyAcceptance_FallbackRuns：零标准任务 + conventions 档案 →
// verify-acceptance 自动登记兜底套件并真实实跑（标准通过、deterministic 行落
// 盘）。L1 最底一级的端到端。
func TestVerifyAcceptance_FallbackRuns(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	writeConventionsProfile(t, dir, "", "go version", "")

	var err error
	captureStdout(t, func() {
		err = runTaskVerifyAcceptanceAt(dir, "", false)
	})
	if err != nil {
		t.Fatalf(`verify-acceptance（兜底）应全过: %v`, err)
	}
	st, lerr := taskpipeline.LoadTaskState(dir, taskRef)
	if lerr != nil {
		t.Fatalf(`LoadTaskState: %v`, lerr)
	}
	if len(st.Acceptance) != 1 || !st.Acceptance[0].Passed {
		t.Fatalf(`兜底标准应已实跑且通过: %+v`, st.Acceptance)
	}
	if st.Acceptance[0].Source != taskpipeline.AcceptanceSourceConventions {
		t.Errorf(`兜底标准应盖 conventions 层，got %q`, st.Acceptance[0].Source)
	}
	entries, _ := checklog.LoadForTask(dir, taskRef)
	found := false
	for _, e := range entries {
		if e.Check == taskpipeline.CheckNameAcceptance && e.Passed {
			found = true
		}
	}
	if !found {
		t.Error(`实跑应落 acceptance deterministic 行`)
	}
}

// TestBuildAndRenderTaskReport: the report assembles every disclosure section
// from TaskState + checklog and renders it as the acceptor's single page.
//
// TestBuildAndRenderTaskReport：验收单从 TaskState + checklog 组装全部披露段
// 并渲染成验收方单页。
func TestBuildAndRenderTaskReport(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	st, err := taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatalf(`LoadTaskState: %v`, err)
	}
	st.Acceptance = []taskpipeline.AcceptanceCriterion{
		{Run: "go build ./...", Source: taskpipeline.AcceptanceSourceStart, Passed: true, AcceptedHeadCommit: "abc"},
		{Run: "go test ./... :: ok", Source: taskpipeline.AcceptanceSourceManual, Passed: false, Output: "FAIL: boom\nsecond line"},
	}
	st.ReviewPassed = true
	st.ReviewRounds = []taskpipeline.ReviewRound{{ReviewedAt: time.Now()}, {ReviewedAt: time.Now()}}
	st.Checklist = append(st.Checklist, taskpipeline.ChecklistItem{ID: 1, Desc: "a", Done: true}, taskpipeline.ChecklistItem{ID: 2, Desc: "b"})
	st.Findings = append(st.Findings,
		taskpipeline.Finding{Content: "退款金额计算越界", Severity: "critical", Status: "open"},
		taskpipeline.Finding{Content: "已修的问题", Severity: "minor", Status: "fixed"},
	)
	st.SpecArtifacts = map[string]taskpipeline.ArtifactRef{"spec": {Path: "specs/x/spec.md", Hash: "aa"}}
	st.ArtifactApprovals = map[string]taskpipeline.ArtifactApproval{"spec": {By: "alice", At: time.Now(), Hash: "aa"}}
	st.Evidence = &tasktypes.TaskEvidence{
		Criteria: 2, CriteriaPassed: 1, ReviewRounds: 2,
		UntestedAreas:  []string{"internal/pay/refund.go"},
		RemainingRisks: []string{"critical: 退款金额计算越界"},
	}
	if err := taskpipeline.SaveTaskState(dir, st); err != nil {
		t.Fatalf(`SaveTaskState: %v`, err)
	}
	// checklog：一条 acceptance deterministic 行 + 一条 acceptance-gate 逃生行。
	if err := checklog.Record(dir, &checklog.Entry{
		Check: taskpipeline.CheckNameAcceptance, Passed: false, Checked: true, TaskRef: taskRef,
		Source: checklog.EvidenceDeterministic,
	}); err != nil {
		t.Fatal(err)
	}
	esc := checklog.EscapeHatchEntry("acceptance-gate", checklog.EscapeReasonOverride, taskRef, "escape-hatch: test")
	esc.TaskRef = taskRef // EscapeHatchEntry 不自动填 TaskRef（生产调用方同样显式补设）
	if err := checklog.Record(dir, esc); err != nil {
		t.Fatal(err)
	}
	if err := taskpipeline.SaveHeldout(dir, taskRef, []taskpipeline.AcceptanceCriterion{{Run: "go version"}}); err != nil {
		t.Fatal(err)
	}

	reloaded, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, reloaded)
	if err != nil {
		t.Fatalf(`buildTaskReport: %v`, err)
	}
	if !rep.HasManualTier || rep.TierCounts[taskpipeline.AcceptanceSourceManual] != 1 {
		t.Errorf(`manual 层探测/计数错误: %+v`, rep.TierCounts)
	}
	if !rep.HeldoutRegistered {
		t.Error(`held-out 侧车应被探测到`)
	}
	if rep.SpecApprovalBy != "alice" {
		t.Errorf(`spec 审批人应读出: %q`, rep.SpecApprovalBy)
	}
	if len(rep.RemainingRisks) != 1 || !strings.Contains(rep.RemainingRisks[0], "critical") {
		t.Errorf(`残留风险应只含 open finding: %v`, rep.RemainingRisks)
	}
	if rep.Escapes["acceptance-gate"] != 1 {
		t.Errorf(`逃生舱库存应记 acceptance-gate×1: %v`, rep.Escapes)
	}
	if rep.EvidenceStrength == "" {
		t.Error(`证据强度应非空（checklog 已有行）`)
	}

	text := renderTaskReport(rep)
	for _, want := range []string{
		"交付验收单: feat/chain-cli",
		"考卷（验收标准 1/2 通过）",
		"(start) go build ./...",
		"(manual) go test ./... :: ok",
		"FAIL: boom",
		"含事后补登标准（manual 层）",
		"held-out 保留集 已登记",
		"spec 已由 alice 审批",
		"未验证面：1 个改动源文件",
		"internal/pay/refund.go",
		"残留风险：1 条 open",
		"critical: 退款金额计算越界",
		"逃生舱：1 次（acceptance-gate×1）",
		"审查：已过（2 轮）",
		"对账单：1/2 勾",
		"forge task verify-acceptance --ref feat/chain-cli",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("验收单应含 %s\n—— 全文:\n%s", want, text)
		}
	}
}

// TestRenderTaskReport_EmptyBranches: pure render branches — no evidence → 未采集完成事实
// + 未验证面未知；零残留 → 无未决 finding；无 spec → 无 spec 产物；零逃生 → 无。
//
// TestRenderTaskReport_EmptyBranches：渲染纯函数的空分支——无完成事实 → 未采集完成事实 +
// 未验证面未知；零残留 → 无未决 finding；无 spec → 无 spec 产物；零逃生 → 无。
func TestRenderTaskReport_EmptyBranches(t *testing.T) {
	rep := &taskReportJSON{TaskRef: "feat/empty", TierCounts: map[string]int{}}
	text := renderTaskReport(rep)
	for _, want := range []string{
		"未采集完成事实",
		"未验证面：未知（未采集完成事实",
		"残留风险：无未决 finding",
		"held-out 保留集 未登记 · 无 spec 产物",
		"逃生舱：无",
		"审查：未审 · 对账单：0/0 勾",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("空报告应含 %s\n—— 全文:\n%s", want, text)
		}
	}
}

// TestReportEscapeDebt（价-1a）：验证类逃生在 report 未验证面渲染为显式
// 披露行——验收方扫未验证面即可见，不必翻 checklog。
// 这里用的是已删除门禁（unused-gate）的记录，只验证渲染这一段；现行写入方是否都被
// 说明表覆盖，见 task_report_escape_debt_test.go。
func TestReportEscapeDebt(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	esc := checklog.EscapeHatchEntry("unused-gate", checklog.EscapeReasonEnv, taskRef, "escape-hatch: test")
	esc.TaskRef = taskRef
	if err := checklog.Record(dir, esc); err != nil {
		t.Fatal(err)
	}
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.EscapeDebt) == 0 {
		t.Fatal("unused-gate 逃生应产 EscapeDebt 行")
	}
	text := renderTaskReport(rep)
	if !strings.Contains(text, "逃生债") || !strings.Contains(text, "internal/ 零引用导出未核查") {
		t.Errorf("未验证面应含逃生债行:\n%s", text)
	}
}

// goal 契约的逃生是验证类：report 的未验证面必须说明它免掉了什么，否则它只出现在
// 逃生库存里，验收方看不出「改后的目标没有重新钉过契约」。
func TestReportEscapeDebt_GoalContract(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	esc := checklog.EscapeHatchEntry(taskpipeline.EscapeGateGoalContract, checklog.EscapeReasonOverride, taskRef, "escape-hatch: goal 契约在任务启动后被修改")
	esc.TaskRef = taskRef
	if err := checklog.Record(dir, esc); err != nil {
		t.Fatal(err)
	}
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	text := renderTaskReport(rep)
	// 断言未验证面那一行本身：库存行本来就含 "goal-contract"，只查它等于没查。
	for _, want := range []string{"逃生债", "[goal-contract×1]", "被改动或读不到，经逃生放行"} {
		if !strings.Contains(text, want) {
			t.Errorf("goal 契约逃生应在未验证面有说明行，缺 %q:\n%s", want, text)
		}
	}
}

// TestReportSelfSupplied（价-1c）：self-refresh 行被计数并渲染提示。
func TestReportSelfSupplied(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	if err := checklog.Record(dir, &checklog.Entry{
		Check: checklog.CheckReviewPass, Passed: true, Checked: true, TaskRef: taskRef,
		Detail: "re-review: baseline re-stamped over changed source by reviewer rev-2; review round 1 passed",
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SelfSupplied < 1 {
		t.Fatalf("self-refresh 应计数, got %d", rep.SelfSupplied)
	}
	if text := renderTaskReport(rep); !strings.Contains(text, "自供申辩") {
		t.Errorf("渲染应含自供申辩行:\n%s", text)
	}
}

// TestReportCountsLoopReset（价-1c）：--reset-loop 人工裁决注记必须计入自供申辩，
// 重置 N 次计 N 条。重置行由真实写入方 ResetLoopExhaustion 落地（写入方与识别方
// 共用单一真相源，任一侧改形态都会在此暴露）；耗尽拦截行按其现有形态手写
// （Passed=false，不是申辩，不计数）。旧实现按 escape-hatch + "reset-loop" 匹配，
// 从未命中。
func TestReportCountsLoopReset(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	st, err := taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatal(err)
	}
	if err := checklog.Record(dir, &checklog.Entry{
		Check: checklog.CheckLoopExhausted, Passed: false, Checked: true, TaskRef: taskRef,
		Detail: "loop exhausted (rounds-exhausted): x — escalation required, complete blocked",
	}); err != nil {
		t.Fatal(err)
	}
	for _, note := range []string{"人工裁决：换方向继续", "人工裁决：再给一轮"} {
		if err := taskpipeline.ResetLoopExhaustion(dir, st, note); err != nil {
			t.Fatal(err)
		}
	}
	st, err = taskpipeline.LoadTaskState(dir, taskRef)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if rep.SelfSupplied != 2 {
		t.Fatalf("两次 reset-loop 注记应恰计 2 条（耗尽拦截行不计）, got %d", rep.SelfSupplied)
	}
	if text := renderTaskReport(rep); !strings.Contains(text, "自供申辩：2 条") {
		t.Errorf("渲染应含自供申辩行:\n%s", text)
	}
}

// TestGateSilentRefErrorMustFail（墙-1c）：--silent 只静默无任务路径——显式
// --ref 解析失败必须非零（--ref HEAD 伪造推进信号的取证形态关闭）。
func TestGateSilentRefErrorMustFail(t *testing.T) {
	dir, _ := setupChainTask(t, "")
	oldWd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	Root.SetArgs([]string{"gate", "task-implement", "--ref", "HEAD", "--silent"})
	Root.SetOut(nil)
	Root.SetErr(nil)
	err := Root.Execute()
	if err == nil {
		t.Fatal(`--ref HEAD --silent 必须非零退出（无效引用不得静默成功）`)
	}
}

// goal 契约的豁免理由要随交付单走到评审眼前：这个豁免 agent 自己就能设置，
// 理由只在审计记录里的话，评审在交付单上就看不到「为什么放行」。与先失败证明的豁免一致。
func TestReportGoalContractLine(t *testing.T) {
	dir, taskRef := setupChainTask(t, "")
	st, _ := taskpipeline.LoadTaskState(dir, taskRef)
	plain, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if plain.GoalContractLine != "" {
		t.Fatalf("没有设置豁免时不应有这一行，got %q", plain.GoalContractLine)
	}

	st.Overrides.GoalContract = "disable"
	st.Overrides.GoalContractReason = "目标在开工后经人确认修订"
	if err := taskpipeline.SaveTaskState(dir, st); err != nil {
		t.Fatal(err)
	}
	st, _ = taskpipeline.LoadTaskState(dir, taskRef)
	rep, err := buildTaskReport(dir, st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rep.GoalContractLine, "目标在开工后经人确认修订") {
		t.Fatalf("交付单应带上豁免理由，got %q", rep.GoalContractLine)
	}
	if text := renderTaskReport(rep); !strings.Contains(text, "目标契约") || !strings.Contains(text, "目标在开工后经人确认修订") {
		t.Fatalf("渲染后的交付单应有带理由的目标契约行:\n%s", text)
	}
}
