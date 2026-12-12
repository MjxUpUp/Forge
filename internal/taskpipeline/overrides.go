package taskpipeline

import (
	"os"
	"strings"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// escapeDisabled 报告 which（"work-activity"/"test-coverage"/"skill-decisions"）逃生舱
// 对本任务是否生效。per-task Overrides 优先于 process-global env（防泄漏路径）；env 留作
// CI/测试 fallback。调用方：work-activity 门禁（executor）、test-coverage 门禁（testcoverage）、
// 以及 skill-decisions guardrail（executor）。
func escapeDisabled(state *TaskState, which, envVar string) bool {
	if state != nil {
		switch which {
		case "work-activity":
			if state.Overrides.WorkActivity == "disable" {
				return true
			}
		case "test-coverage":
			if state.Overrides.TestCoverage == "disable" {
				return true
			}
		case "acceptance-gate":
			if state.Overrides.AcceptanceGate == "disable" {
				return true
			}
		case "skill-decisions":
			if state.Overrides.SkillDecisions == "disable" {
				return true
			}
		case "doc-gate":
			if state.Overrides.DocGate == "disable" {
				return true
			}
		case "artifact-chain":
			if state.Overrides.ArtifactChain == "disable" {
				return true
			}
		}
	}
	return os.Getenv(envVar) == "disable"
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

// GoalContractOverridden 报告任务的豁免设置里是否打开了 goal 契约的豁免。
// 与 RedFirstOverridden 同理：只看 per-task Overrides，不支持环境变量——豁免放行的是
// 「改目标等于改判据」这条阻断，必须带理由（见 TaskOverrides.GoalContractReason）。
// 理由为空时不算打开：命令行会强制理由必填，这里再守一道，手改任务状态只写豁免标志
// 的，放不了行。
func GoalContractOverridden(o tasktypes.TaskOverrides) bool {
	return o.GoalContract == "disable" && strings.TrimSpace(o.GoalContractReason) != ""
}

// taskEscapeHatchRecorded 报告任务的 checklog 是否含任一 CheckEscapeHatch 条目。
// 这是 env 形式逃生（FORGE_TEST_COVERAGE=disable 等）的封顶信号：它们经
// escapeDisabled 绕过、不动 state.Overrides，但每个 bypass 分支都会记录逃生舱条目。
func taskEscapeHatchRecorded(root, taskRef string) (bool, error) {
	entries, err := checklog.LoadForTask(root, taskRef)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Check == checklog.CheckEscapeHatch {
			return true, nil
		}
	}
	return false, nil
}

const (
	// escapeWorkActivity / escapeTestCoverage / escapeAcceptanceGate / escapeSkillDecisions: the which keys of escapeDisabled.
	// escapeWorkActivity / escapeTestCoverage / escapeAcceptanceGate / escapeSkillDecisions: escapeDisabled 的 which 键。
	escapeWorkActivity   = "work-activity"
	escapeTestCoverage   = "test-coverage"
	escapeAcceptanceGate = "acceptance-gate"
	escapeSkillDecisions = "skill-decisions"
	escapeDocGate        = "doc-gate"
	// escapeSelfReport：自报一致性门禁的 which 键。v1 仅 env 逃生（上方 switch 无
	// case——per-task override flag 留给需要时再扩 TaskOverrides 面）。
	escapeSelfReport = "self-report"
	// envWorkActivity: the global env for the work-activity escape hatch (executor getDisableWorkActivity).
	// envWorkActivity: work-activity 逃生舱对应的全局 env（executor getDisableWorkActivity）。
	envWorkActivity = "FORGE_WORK_ACTIVITY"
)
