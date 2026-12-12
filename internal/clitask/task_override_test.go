package clitask

// task_override_test.go — describeOverrides 单元测试：skill-decisions 的显示、空状态，以及
// 已删除门禁的开关不再被显示成有效的逃生舱。CLI flag→state.Overrides 映射的端到端行为、
// 以及哪些开关已没有效果，见 task_override_honesty_test.go。

import (
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/taskpipeline"
)

func TestDescribeOverrides_SkillDecisions(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{SkillDecisions: "disable"})
	if !strings.Contains(got, "skill-decisions=disable") {
		t.Errorf(`describeOverrides 应含 "skill-decisions=disable"，got: %s`, got)
	}
}

// test-coverage、doc-gate、artifact-chain 对应的门禁已删除，`forge task override` 也没有
// 注册这三个开关。任务状态里即使还留着这些字段（旧任务，或手改），也不把它们列成
// 有效的逃生舱——列出来会让人以为有一道门禁被豁免了。
func TestDescribeOverrides_DeletedGatesAreNotListed(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{
		TestCoverage:   "disable",
		DocGate:        "disable",
		ArtifactChain:  "disable",
		AcceptanceGate: "disable",
	})
	for _, gone := range []string{"test-coverage", "doc-gate", "artifact-chain"} {
		if strings.Contains(got, gone) {
			t.Errorf("已删除门禁的开关 %q 不应被列成有效的逃生舱，got: %q", gone, got)
		}
	}
	if got != "acceptance-gate=disable" {
		t.Errorf("有效的开关照常显示，got: %q", got)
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

// TestTaskOverrideCmdShortNoWorkActivityLie：override 的简介不得谎报任何一类开关的效果。
// 它最初（2026-08）防的是「笼统声称降强度到 Weak」对 work-activity 用户是谎言。现在
// work-activity 连检查都没有了，简介要如实说它没有效果；验证类的证据缩放豁免仍要提及。
func TestTaskOverrideCmdShortNoWorkActivityLie(t *testing.T) {
	short := taskOverrideCmd.Short
	if !strings.Contains(short, "--work-activity 与 --skill-decisions 已没有效果") {
		t.Errorf(`override Short 必须声明 work-activity 与 skill-decisions 已没有效果，got: %q`, short)
	}
	if !strings.Contains(short, "重证据按证据缩放豁免") {
		t.Errorf(`override Short 必须提及验证类逃生的证据缩放豁免，got: %q`, short)
	}
}
