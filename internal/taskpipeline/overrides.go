package taskpipeline

import (
	"os"
	"strings"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// escapeDisabled 报告 which 逃生舱对本任务是否生效。per-task Overrides 优先于
// process-global env（防泄漏路径）；env 留作 CI/测试 fallback。
// 调用方：acceptance-gate（acceptance、acceptance_register）、self-report（selfreport）、
// work-activity（executor 的 getDisableWorkActivity——现行流水线里没有门禁会调用那一支，
// 保留是为了读旧数据时识别节奏类逃生记录）。
func escapeDisabled(state *TaskState, which, envVar string) bool {
	if state != nil {
		switch which {
		case "work-activity":
			if state.Overrides.WorkActivity == "disable" {
				return true
			}
		case "acceptance-gate":
			if state.Overrides.AcceptanceGate == "disable" {
				return true
			}
		}
	}
	return os.Getenv(envVar) == "disable"
}

// escapeOrigin 按 escapeDisabled 的优先级返回逃生记录应记的 reason/owner：
// per-task override 优先于环境变量。两者都放行，但审计记录必须如实写出是哪条
// 路径生效——否则事后分不出任务级豁免与环境变量。
func escapeOrigin(state *TaskState, overrideOn bool) (reason, owner string) {
	if overrideOn && state != nil {
		return checklog.EscapeReasonOverride, state.TaskRef
	}
	return checklog.EscapeReasonEnv, "env"
}

// acceptanceGateOrigin 返回 acceptance-gate 逃生记录应记的 reason/owner。
func acceptanceGateOrigin(state *TaskState) (reason, owner string) {
	return escapeOrigin(state, state != nil && state.Overrides.AcceptanceGate == "disable")
}

// workActivityOrigin 返回 work-activity 逃生记录应记的 reason/owner。
func workActivityOrigin(state *TaskState) (reason, owner string) {
	return escapeOrigin(state, state != nil && state.Overrides.WorkActivity == "disable")
}

// EscapeGateRedFirst 是先失败证明豁免在审计记录里使用的检查名。
const EscapeGateRedFirst = "red-first"

// RedFirstOverridden 报告任务的豁免设置里是否打开了先失败证明的豁免。与其他逃生舱不同，
// 它只看 per-task Overrides，不支持环境变量：这个豁免必须带理由（见 TaskOverrides.
// RedFirstReason），是一个需要留下说明的显式决定，不应该能用一个环境变量静默打开。
func RedFirstOverridden(o tasktypes.TaskOverrides) bool {
	return o.RedFirst == "disable"
}

// EscapeGateGoalContract 是 goal 契约豁免在审计记录里使用的检查名。
const EscapeGateGoalContract = "goal-contract"

// EscapeGateAllowGreen 是 --allow-green 真正豁免了「开工即通过」的红记录时
// 在审计记录里使用的检查名（task start 当场写）。
const EscapeGateAllowGreen = "allow-green"

// EscapeGateEmptyCriteria 是 --allow-empty-criteria 真正跳过了「带 --change
// 启动必须有判据」的拒绝时在审计记录里使用的检查名（task start 当场写）。
const EscapeGateEmptyCriteria = "empty-criteria"

// GoalContractOverridden 报告任务的豁免设置里是否打开了 goal 契约的豁免。
// 与 RedFirstOverridden 同理：只看 per-task Overrides，不支持环境变量——豁免放行的是
// 「改目标等于改判据」这条阻断，必须带理由（见 TaskOverrides.GoalContractReason）。
// 理由为空时不算打开：命令行会强制理由必填，这里再守一道，手改任务状态只写豁免标志
// 的，放不了行。
func GoalContractOverridden(o tasktypes.TaskOverrides) bool {
	return o.GoalContract == "disable" && strings.TrimSpace(o.GoalContractReason) != ""
}

// taskEscapeHatchCount 返回本任务 checklog 里实际写下的逃生记录条数。
//
// 这是「逃生次数」的唯一口径：触发了才算，按记录条数计。逃生真正放行某个门禁时
// 由触发点写一条逃生记录（包括 task start 当场生效的 --allow-green /
// --allow-empty-criteria），与 `task complete` 的逃生舱库存、交付单的逃生舱统计
// 读的是同一份记录。
func taskEscapeHatchCount(root, taskRef string) int {
	entries, err := checklog.LoadForTask(root, taskRef)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.Check == checklog.CheckEscapeHatch {
			n++
		}
	}
	return n
}

const (
	// escapeWorkActivity / escapeAcceptanceGate: escapeDisabled 的 which 键。
	escapeWorkActivity   = "work-activity"
	escapeAcceptanceGate = "acceptance-gate"
	// escapeSelfReport：自报一致性门禁的 which 键。v1 仅 env 逃生（上方 switch 无
	// case——per-task override flag 留给需要时再扩 TaskOverrides 面）。
	escapeSelfReport = "self-report"
	// envWorkActivity：work-activity 逃生舱对应的全局 env。现行流水线里没有门禁会调用
	// 那一支；常量留着是因为旧审计记录里出现过这个名字，判定旧数据时要认得它。
	envWorkActivity = "FORGE_WORK_ACTIVITY"
)
