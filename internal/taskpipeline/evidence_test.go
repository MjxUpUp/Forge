package taskpipeline

import (
	"testing"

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
		Overrides:    tasktypes.TaskOverrides{WorkActivity: "disable"},
		AllowGreen:   true,
		Findings: []tasktypes.Finding{
			{Severity: "P1", Content: "still open", Status: "open"},
			{Severity: "P2", Content: "fixed", Status: "fixed"},
		},
	}
	ev := BuildTaskEvidence(".", state)
	if ev.Criteria != 3 || ev.CriteriaPassed != 2 {
		t.Fatalf("criteria: %+v", ev)
	}
	if ev.RedFirstTrials != 2 || ev.RedFirstClosed != 1 {
		t.Fatalf("red first: trials=%d closed=%d", ev.RedFirstTrials, ev.RedFirstClosed)
	}
	if ev.ReviewRounds != 2 || ev.ReviewScore == nil || *ev.ReviewScore != 88 {
		t.Fatalf("review: %+v", ev)
	}
	// 一个 override + allow-green = 2 次逃生
	if ev.Escapes != 2 {
		t.Fatalf("escapes=%d", ev.Escapes)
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
