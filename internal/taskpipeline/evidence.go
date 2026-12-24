package taskpipeline

import (
	"fmt"

	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// BuildTaskEvidence 汇总任务完成时可观测的事实。它不计算任何分数：
// 逃生舱与红先绿的代价由事实本身表达（次数、是否闭合），不由加权分表达。
func BuildTaskEvidence(root string, state *TaskState) *tasktypes.TaskEvidence {
	ev := &tasktypes.TaskEvidence{
		Criteria:     len(state.Acceptance),
		ReviewRounds: len(state.ReviewRounds),
	}
	for _, c := range state.Acceptance {
		if c.Passed {
			ev.CriteriaPassed++
		}
	}
	for _, r := range state.RedAttempts {
		// 被豁免的红记录没有跑到测试，不是有效的先失败证明：不计入尝试数和已闭合数，
		// 单独计数。是否被豁免由 IsExcusedRedAttempt 判定，完成时的检查用的是同一个函数
		// （见本包的 redfirst_reason.go）。
		if IsExcusedRedAttempt(state.Overrides, r) {
			ev.RedFirstExcused++
			continue
		}
		ev.RedFirstTrials++
		want := NormalizeGoTestRun(r.Run)
		for _, c := range state.Acceptance {
			if c.Passed && NormalizeGoTestRun(c.Run) == want {
				ev.RedFirstClosed++
				break
			}
		}
	}
	if state.ReviewScore != nil {
		v := *state.ReviewScore
		ev.ReviewScore = &v
	}
	// 逃生次数统一为「触发了才算」：本任务 checklog 里实际写下的逃生记录条数。
	// 只在任务状态里设置了开关（--acceptance-gate / --allow-green /
	// --allow-empty-criteria 等）而没有真正放行任何门禁的，不算逃生；真正放行时
	// 触发点会写一条逃生记录（含 task start 当场生效的 --allow-green /
	// --allow-empty-criteria）。与 task complete 的逃生舱库存、交付单的逃生舱
	// 统计同源。
	ev.Escapes = taskEscapeHatchCount(root, state.TaskRef)
	// 未测面必须总是现算（不依赖历史 Score）：逃生激活时按无视逃生的配对口径披露。
	ev.UntestedAreas = CoveragePairingForDisclosure(root, state)
	var open []tasktypes.Finding
	for _, f := range state.Findings {
		if f.Status == "open" {
			open = append(open, f)
		}
	}
	for i, f := range open {
		if i >= 5 {
			ev.RemainingRisks = append(ev.RemainingRisks, fmt.Sprintf("（其余 %d 条 open 发现未逐条列出——用 forge task context 查全量）", len(open)-5))
			break
		}
		sev := f.Severity
		if sev == "" {
			sev = "unrated"
		}
		ev.RemainingRisks = append(ev.RemainingRisks, sev+": "+f.Content)
	}
	return ev
}
