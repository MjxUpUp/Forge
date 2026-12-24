package taskpipeline

import (
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

func TestBuildTaskEvidence(t *testing.T) {
	score := 88
	state := &TaskState{
		TaskRef: "feat/x",
		Acceptance: []tasktypes.AcceptanceCriterion{
			{Run: "go test ./a", Passed: true},
			{Run: "go test ./b", Passed: true},
			{Run: "go test ./c"},
		},
		RedAttempts: []tasktypes.RedAttempt{
			{Run: "go test ./a", Exit: 1},
			{Run: "go test ./zzz", Exit: 1},
		},
		ReviewRounds: []tasktypes.ReviewRound{{Reviewer: "rev-1"}, {Reviewer: "rev-1"}},
		ReviewScore:  &score,
		Overrides:    tasktypes.TaskOverrides{AcceptanceGate: "disable"},
		AllowGreen:   true,
		Findings: []tasktypes.Finding{
			{Severity: "P1", Content: "still open", Status: "open"},
			{Severity: "P2", Content: "fixed", Status: "fixed"},
		},
	}
	// 逃生次数统一为「实际触发过的逃生记录条数」：两条记录就是 2 次，
	// 状态里设置了开关（AcceptanceGate / AllowGreen）不额外计数。
	root := t.TempDir()
	for _, gate := range []string{"acceptance-gate", EscapeGateRedFirst} {
		row := checklog.EscapeHatchEntry(gate, checklog.EscapeReasonOverride, state.TaskRef, "escape-hatch: test")
		row.TaskRef = state.TaskRef
		if err := checklog.Record(root, row); err != nil {
			t.Fatal(err)
		}
	}
	ev := BuildTaskEvidence(root, state)
	if ev.Criteria != 3 || ev.CriteriaPassed != 2 {
		t.Fatalf("criteria: %+v", ev)
	}
	if ev.RedFirstTrials != 2 || ev.RedFirstClosed != 1 {
		t.Fatalf("red first: trials=%d closed=%d", ev.RedFirstTrials, ev.RedFirstClosed)
	}
	if ev.ReviewRounds != 2 || ev.ReviewScore == nil || *ev.ReviewScore != 88 {
		t.Fatalf("review: %+v", ev)
	}
	if ev.Escapes != 2 {
		t.Fatalf("escapes=%d，想要 2（两条逃生记录）", ev.Escapes)
	}
	if len(ev.RemainingRisks) != 1 {
		t.Fatalf("risks=%v", ev.RemainingRisks)
	}
}

// TestBuildTaskEvidence_ExcusedRedAttemptsNotCountedAsTrials 钉住完成事实里先失败证明的
// 计数：被豁免的红记录没有跑到测试，不是有效的先失败证明，不计入「尝试数」和「已闭合数」，
// 单独计入 RedFirstExcused。此前每一条红记录都被算作一次尝试，不论它是否运行过测试。
func TestBuildTaskEvidence_ExcusedRedAttemptsNotCountedAsTrials(t *testing.T) {
	valid := tasktypes.RedAttempt{
		Run: "go test ./...", Exit: 1,
		NoTestRan: "", TestRanJudged: true,
	}
	excused := tasktypes.RedAttempt{
		Run: "test -f missing.txt", Exit: 1,
		NoTestRan: "Node 找不到测试文件", TestRanJudged: true,
	}
	state := func(overrides tasktypes.TaskOverrides, attempts ...tasktypes.RedAttempt) *TaskState {
		return &TaskState{
			Acceptance:  []tasktypes.AcceptanceCriterion{{Run: "go test ./...", Passed: true}},
			Overrides:   overrides,
			RedAttempts: attempts,
		}
	}

	// 没有设置豁免：被豁免的记录不存在，两条都按原样计数。
	ev := BuildTaskEvidence("", state(tasktypes.TaskOverrides{}, valid, excused))
	if ev.RedFirstTrials != 2 || ev.RedFirstClosed != 1 || ev.RedFirstExcused != 0 {
		t.Fatalf("没有豁免时不应该有被豁免的记录: %+v", ev)
	}

	// 设置了豁免：没有跑到测试的那条不算尝试，单独计数。
	on := tasktypes.TaskOverrides{RedFirst: "disable", RedFirstReason: "任务在规则收紧之前开工"}
	ev = BuildTaskEvidence("", state(on, valid, excused))
	if ev.RedFirstTrials != 1 {
		t.Fatalf("被豁免的记录不应计入先失败证明的尝试数, want 1, got %d", ev.RedFirstTrials)
	}
	if ev.RedFirstClosed != 1 {
		t.Fatalf("有效的记录已闭合，应计 1, got %d", ev.RedFirstClosed)
	}
	if ev.RedFirstExcused != 1 {
		t.Fatalf("应单独记下 1 条被豁免的记录, got %d", ev.RedFirstExcused)
	}
}

// TestBuildTaskEvidence_OldFormatExcusedRecord 与上一条测试相同，但记录是旧格式：登记时
// 还没有保存判定结论（TestRanJudged 为 false、NoTestRan 为空），只能按已保存的输出判断。
// 独立评审发现了这里的不一致：完成时的检查按已保存的输出判定它被豁免并放行了任务，
// 事实清单却仍把它算作一次有效的先失败证明。现在两处用同一个判断。
func TestBuildTaskEvidence_OldFormatExcusedRecord(t *testing.T) {
	old := tasktypes.RedAttempt{
		Run: "test -f missing.txt", Exit: 1,
		// 旧格式：没有登记时的判定结论，只有保存下来的输出。
		Output: "Could not find 'missing.txt'",
	}
	on := tasktypes.TaskOverrides{RedFirst: "disable", RedFirstReason: "任务在规则收紧之前开工"}
	state := &TaskState{
		Overrides:   on,
		RedAttempts: []tasktypes.RedAttempt{old},
	}
	if !IsExcusedRedAttempt(state.Overrides, old) {
		t.Fatal("前提不成立：这条旧格式的记录应被判定为已豁免")
	}
	ev := BuildTaskEvidence("", state)
	if ev.RedFirstTrials != 0 || ev.RedFirstClosed != 0 {
		t.Fatalf("被豁免的旧格式记录不应计入先失败证明的尝试数: %+v", ev)
	}
	if ev.RedFirstExcused != 1 {
		t.Fatalf("应单独记下 1 条被豁免的记录, got %+v", ev)
	}
}

// 完成事实里的「逃生次数」只数有对应检查的开关。
//
// --work-activity、--skill-decisions 对应的检查已随 task-verify 门禁在 2.0.0 删除，
// 设置它们不会跳过任何检查。把它们算成「逃生」会让一个什么都没豁免的任务在完成时
// 显示「逃生 1 次」——与说明这两个开关已无效的方向正好相反。
// 对应检查已删除的另外几个开关不再是 TaskOverrides 的字段，无从计入。
func TestBuildTaskEvidence_IneffectiveOverridesAreNotEscapes(t *testing.T) {
	state := &TaskState{
		TaskRef:   "feat/ineffective",
		Overrides: tasktypes.TaskOverrides{WorkActivity: "disable"},
	}
	if ev := BuildTaskEvidence(".", state); ev.Escapes != 0 {
		t.Errorf("没有对应检查的开关不应计入逃生次数，得到 %d", ev.Escapes)
	}
}

// 只在状态里设置了开关、没有真正放行任何门禁（没有逃生记录）：不算逃生。
// 逃生次数只认「触发了才算」——实际放行时写入的逃生记录条数。
func TestBuildTaskEvidence_OverrideSetWithoutTriggerIsNotEscape(t *testing.T) {
	state := &TaskState{
		TaskRef:            "feat/untriggered",
		Overrides:          tasktypes.TaskOverrides{AcceptanceGate: "disable"},
		AllowGreen:         true,
		AllowEmptyCriteria: true,
	}
	if ev := BuildTaskEvidence(t.TempDir(), state); ev.Escapes != 0 {
		t.Errorf("只设置了开关、没有逃生记录时不应计入逃生次数，得到 %d", ev.Escapes)
	}
}

// 「触发了才算」这条路径：任务没有设置任何按开关计数的逃生舱，但审计记录里有一条
// 逃生记录（--red-first、--goal-contract 被触发时写入，或 2.0.0 之前用 work-activity
// 豁免时写入）。逃生次数要把它算进去。无效开关不再计数之后，这些任务的逃生次数
// 全靠这一步——没有测试钉住的话，它被改坏时这类逃生会悄悄从次数里消失。
func TestBuildTaskEvidence_RecordedEscapeIsCounted(t *testing.T) {
	root := t.TempDir()
	state := &TaskState{TaskRef: "feat/recorded"}
	row := checklog.EscapeHatchEntry(EscapeGateRedFirst, checklog.EscapeReasonOverride, state.TaskRef,
		"先失败证明已豁免：go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试；理由：旧任务；命令：go test ./...")
	row.TaskRef = state.TaskRef
	if err := checklog.Record(root, row); err != nil {
		t.Fatal(err)
	}
	if ev := BuildTaskEvidence(root, state); ev.Escapes != 1 {
		t.Errorf("审计记录里有一条逃生记录时应计入 1 次逃生，得到 %d", ev.Escapes)
	}
	// 多条记录按条数计（不再「不管几条只加 1」）。
	row2 := checklog.EscapeHatchEntry(EscapeGateGoalContract, checklog.EscapeReasonOverride, state.TaskRef, "escape-hatch: goal 契约在任务启动后被修改")
	row2.TaskRef = state.TaskRef
	if err := checklog.Record(root, row2); err != nil {
		t.Fatal(err)
	}
	if ev := BuildTaskEvidence(root, state); ev.Escapes != 2 {
		t.Errorf("两条逃生记录应计入 2 次逃生，得到 %d", ev.Escapes)
	}
	// 没有记录也没有开关：0 次。
	if ev := BuildTaskEvidence(root, &TaskState{TaskRef: "feat/nothing"}); ev.Escapes != 0 {
		t.Errorf("没有逃生记录也没有开关时应为 0 次，得到 %d", ev.Escapes)
	}
}
