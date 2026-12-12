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
	// 逃生次数只数有对应检查的任务级开关。--work-activity、--skill-decisions 对应的检查
	// 已随 task-verify 门禁在 2.0.0 删除，设置它们不会跳过任何检查，不算逃生；三个早已没有
	// 注册开关的遗留字段（test-coverage、doc-gate、artifact-chain）同理。
	// --red-first 与 --goal-contract 不在这里数：它们是「触发了才算」，触发时会写一条逃生记录，
	// 由下面的 taskEscapeHatchRecorded 计入。
	if state.Overrides.AcceptanceGate != "" {
		ev.Escapes++
	}
	if state.AllowGreen {
		ev.Escapes++
	}
	if state.AllowEmptyCriteria {
		ev.Escapes++
	}
	if recorded, err := taskEscapeHatchRecorded(root, state.TaskRef); err == nil && recorded {
		ev.Escapes++
	}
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
