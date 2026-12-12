package clitask

import (
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/taskpipeline"
)

// `forge task override` 的帮助、设置后的输出和状态显示，必须如实说明哪些开关已经没有效果。
//
// work-activity 与 skill-decisions 对应的检查已随 2.0.0 删除（task-verify 门禁移除后，
// 这两项检查在现行流水线里没有入口）。开关本身按「命令面只增不删」的承诺保留，但不能再
// 宣传它们会跳过某道门禁——设了没有效果，使用者却以为已经豁免。
//
// TestTaskOverrideCmd_IsHonestAboutIneffectiveSwitches 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestTaskOverrideCmd_IsHonestAboutIneffectiveSwitches(t *testing.T) {
	cmd := taskOverrideCmd
	for _, flag := range []string{"work-activity", "skill-decisions"} {
		f := cmd.Flags().Lookup(flag)
		if f == nil {
			t.Fatalf("--%s 应仍然注册（命令面只增不删）", flag)
		}
		// 「设为 disable 跳过 …门禁」是旧说法，声称设置后能跳过一道门禁。
		if strings.Contains(f.Usage, "设为 disable 跳过") {
			t.Errorf("--%s 的帮助仍说它会跳过检查，但它对应的检查已删除：%q", flag, f.Usage)
		}
		if !strings.Contains(f.Usage, "没有效果") {
			t.Errorf("--%s 的帮助应写明设置后没有效果，得到：%q", flag, f.Usage)
		}
	}
	if strings.Contains(cmd.Short, "work-activity 是节奏门禁不降强度") {
		t.Errorf("命令简介仍在介绍 work-activity 的降强度规则，应改为说明它没有效果：%q", cmd.Short)
	}
}

// 设置一个已经没有效果的开关：命令成功，但输出要说清楚它不起作用，不能只说「已设置」。
func TestTaskOverride_IneffectiveSwitchSaysSoInOutput(t *testing.T) {
	t.Setenv(`FORGE_DATA_HOME`, t.TempDir())
	t.Setenv(`HOME`, t.TempDir())
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "config", "user.name", "t")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	if out, errs, code := runForge(t, dir, "change", "init"); code != 0 {
		t.Fatalf("change init: %s %s", out, errs)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "init")
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/ghost", "--branch",
		"--accept", "true ::", "--red-first-waived", "测试开关的输出文字，没有行为改动"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}

	out, errs, code := runForge(t, dir, "task", "override", "--ref", "feat/ghost", "--work-activity", "disable")
	if code != 0 {
		t.Fatalf("设置 work-activity 应成功: %s %s", out, errs)
	}
	for _, want := range []string{"work-activity=disable", "没有效果"} {
		if !strings.Contains(out, want) {
			t.Errorf("设置后的输出应包含 %q，得到：%s", want, out)
		}
	}

	// 不带开关：列出当前设置，同样说明。
	out, _, code = runForge(t, dir, "task", "override", "--ref", "feat/ghost")
	if code != 0 {
		t.Fatalf("查看当前设置应成功: %s", out)
	}
	if !strings.Contains(out, "work-activity=disable") || !strings.Contains(out, "没有效果") {
		t.Errorf("查看当前设置的输出应说明 work-activity 没有效果，得到：%s", out)
	}
}

// 状态显示：没有效果的开关要带标注，有效的照旧。
func TestDescribeOverrides_MarksIneffectiveSwitches(t *testing.T) {
	got := describeOverrides(taskpipeline.TaskOverrides{
		WorkActivity:   "disable",
		SkillDecisions: "disable",
		AcceptanceGate: "disable",
	})
	for _, want := range []string{"work-activity=disable（没有效果）", "skill-decisions=disable（没有效果）", "acceptance-gate=disable"} {
		if !strings.Contains(got, want) {
			t.Errorf("状态显示应包含 %q，得到：%q", want, got)
		}
	}
	// 只有一项时不得带分隔逗号——否则读起来像后面还有内容。
	if only := describeOverrides(taskpipeline.TaskOverrides{WorkActivity: "disable"}); only != "work-activity=disable（没有效果）" {
		t.Errorf("只有 work-activity 时的显示应为带标注的一项，得到：%q", only)
	}
}
