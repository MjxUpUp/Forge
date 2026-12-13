package clitask

// task_override_test.go — describeOverrides 单元测试：空状态、各开关的显示。CLI flag→state.Overrides
// 映射的端到端行为见 task_redfirst_test.go；对应检查已删除的开关已被移除，见
// task_removed_switches_test.go。

import (
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/taskpipeline"
)

// 各个有效的开关都显示出来，顺序稳定。
func TestDescribeOverrides_AllSwitches(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{
		AcceptanceGate: "disable",
		RedFirst:       "disable", RedFirstReason: "旧任务",
	})
	for _, want := range []string{"acceptance-gate=disable", "red-first=disable（理由：旧任务）"} {
		if !strings.Contains(got, want) {
			t.Errorf("describeOverrides 应含 %q，got: %q", want, got)
		}
	}
}

func TestDescribeOverrides_Empty(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{})
	if got != "（无）" {
		t.Errorf(`空状态应显示 "（无）"，got: %q`, got)
	}
}

// 只有豁免标志、没有理由的 goal-contract 豁免不生效（taskpipeline.GoalContractOverridden
// 要求理由非空）。命令行设不出这种状态，但任务状态可以被手改——显示不得让人以为已经豁免。
func TestDescribeOverrides_GoalContractWithoutReasonIsNotInEffect(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{GoalContract: "disable"})
	if got != "goal-contract=disable（缺理由，未生效）" {
		t.Errorf("没有理由的豁免应显示为未生效，got: %q", got)
	}
}

// override 的简介必须提及验证类逃生的证据缩放豁免（它最初防的是「笼统声称降强度到 Weak」
// 对某些开关是谎言；那些开关现在已移除，但这一条断言仍然有效）。
func TestTaskOverrideCmdShortMentionsEvidenceScaling(t *testing.T) {
	short := taskOverrideCmd.Short
	if !strings.Contains(short, "重证据按证据缩放豁免") {
		t.Errorf(`override Short 必须提及验证类逃生的证据缩放豁免，got: %q`, short)
	}
}
