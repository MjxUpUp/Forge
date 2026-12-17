package taskpipeline

import "testing"

// TestEscapeDisabled_Precedence pins plan 5: per-task Overrides takes precedence, global env serves as fallback.
//
// TestEscapeDisabled_Precedence 钉住方案5：per-task Overrides 优先判定，全局 env 作
// fallback——防一个任务逃生泄漏到同 shell 的其他任务（「假硬门禁」反噬的根因）。
// 用例用 acceptance-gate（现在仍有效的逃生舱）和 work-activity（现行流水线里没有门禁调用，
// 留着只为读旧数据）两种 which；两者走同一个函数，规则一致。
func TestEscapeDisabled_Precedence(t *testing.T) {
	t.Setenv("FORGE_WORK_ACTIVITY", "disable")
	t.Setenv("FORGE_ACCEPTANCE_GATE", "disable")

	// 无 override → env 生效（fallback）。
	if !escapeDisabled(&TaskState{}, escapeWorkActivity, envWorkActivity) {
		t.Error("env set, no override: want disabled=true (env fallback)")
	}
	if !escapeDisabled(&TaskState{}, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		t.Error("env set, no override (acceptance-gate): want disabled=true (env fallback)")
	}
	// override 显式空（""）不取消 env——override 仅在值"disable"时生效，env 仍是 fallback。
	if !escapeDisabled(&TaskState{Overrides: TaskOverrides{WorkActivity: ""}}, escapeWorkActivity, envWorkActivity) {
		t.Error("env set + empty override: env fallback should still fire")
	}
}

// TestEscapeDisabled_NoEnvNoOverride: neither override nor env → not disabled.
//
// TestEscapeDisabled_NoEnvNoOverride：既无 override 也无 env → 不禁用。
func TestEscapeDisabled_NoEnvNoOverride(t *testing.T) {
	t.Setenv("FORGE_WORK_ACTIVITY", "")
	t.Setenv("FORGE_ACCEPTANCE_GATE", "")
	s := &TaskState{}
	if escapeDisabled(s, escapeWorkActivity, envWorkActivity) {
		t.Error("no env, no override (work-activity): want disabled=false")
	}
	if escapeDisabled(s, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		t.Error("no env, no override (acceptance-gate): want disabled=false")
	}
}

// TestEscapeDisabled_OverrideOnly: override=disable fires while env unset — per-task path works independently.
//
// TestEscapeDisabled_OverrideOnly：override=disable 生效而 env 未设——per-task 路径独立可用。
func TestEscapeDisabled_OverrideOnly(t *testing.T) {
	t.Setenv("FORGE_WORK_ACTIVITY", "")
	t.Setenv("FORGE_ACCEPTANCE_GATE", "")
	s := &TaskState{Overrides: TaskOverrides{WorkActivity: "disable", AcceptanceGate: "disable"}}
	if !escapeDisabled(s, escapeWorkActivity, envWorkActivity) {
		t.Error("override=disable, no env (work-activity): want disabled=true")
	}
	if !escapeDisabled(s, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		t.Error("override=disable, no env (acceptance-gate): want disabled=true")
	}
}

// TestEscapeDisabled_NilState: nil state does not panic, falls back to env.
//
// TestEscapeDisabled_NilState：nil state 不 panic，回落 env 判定。
func TestEscapeDisabled_NilState(t *testing.T) {
	t.Setenv("FORGE_ACCEPTANCE_GATE", "disable")
	if !escapeDisabled(nil, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		t.Error("nil state + env set: want disabled=true (env fallback, no panic)")
	}
}

// 对应检查已删除的开关，escapeDisabled 不再有它们的专属分支：即使任务状态里还留着那个
// 开关（旧版本写出的），也不因它而判为生效。只在 env 设了的时候才按 env 回落。
// 对照：仍然有效的 acceptance-gate 在同样条件下会生效。
func TestEscapeDisabled_RemovedSwitchesHaveNoBranch(t *testing.T) {
	t.Setenv("FORGE_TEST_COVERAGE", "")
	t.Setenv("FORGE_ACCEPTANCE_GATE", "")
	s := &TaskState{Overrides: TaskOverrides{TestCoverage: "disable", AcceptanceGate: "disable"}}
	if escapeDisabled(s, "test-coverage", "FORGE_TEST_COVERAGE") {
		t.Error("test-coverage 已没有专属分支：任务状态里留着它，也不应判为生效")
	}
	if !escapeDisabled(s, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		t.Error("对照组：acceptance-gate 仍有专属分支，任务状态里设置了就应生效")
	}
}
