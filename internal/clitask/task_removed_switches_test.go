package clitask

import (
	"strings"
	"testing"
)

// 对应检查已经删除的逃生舱开关不再出现在命令面上。
//
// --work-activity、--skill-decisions 对应的检查随 task-verify 门禁在 2.0.0 删除；
// 留着开关只会让人以为设了它能跳过某道门禁。开关、读取它们的代码、以及兼容快照里的
// 相应成员一起移除。
//
// TestRemovedOverrideSwitchesAreGone 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestRemovedOverrideSwitchesAreGone(t *testing.T) {
	for _, flag := range []string{"work-activity", "skill-decisions"} {
		if taskOverrideCmd.Flags().Lookup(flag) != nil {
			t.Errorf("--%s 对应的检查已删除，开关应已从 task override 移除", flag)
		}
	}
	// 有效的开关不受影响。
	for _, flag := range []string{"acceptance-gate", "red-first", "goal-contract", "reason", "ref"} {
		if taskOverrideCmd.Flags().Lookup(flag) == nil {
			t.Errorf("--%s 是有效的开关，应仍在 task override 上", flag)
		}
	}
	// 用法与说明里不再提这两个开关。
	for _, text := range []string{taskOverrideCmd.Use, taskOverrideCmd.Short, taskOverrideCmd.Long} {
		for _, flag := range []string{"work-activity", "skill-decisions"} {
			if strings.Contains(text, flag) {
				t.Errorf("task override 的说明里不应再出现 %q：%q", flag, text)
			}
		}
	}
}
