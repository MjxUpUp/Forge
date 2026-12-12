package taskpipeline

import (
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
)

// 工作节奏门禁的逃生记录写出来之后，必须被证据统计认作节奏类——不降档。
//
// 判定（checklog.isRhythmEscapeHatch）看的是记录 Detail 的固定开头。checklog 的测试用的是
// 手抄的文案，写入方改一个词它照样通过；这里跑真实的写入方，把写出的记录交给统计，
// 两边一旦漂移，这条测试就失败。文案在 8133c050 改过一次。
//
// 两种打开方式（任务级豁免、环境变量）各走一遍：它们现在共用同一个写入点，哪天分成两处、
// 其中一处换了文案，这里会响。
//
// 守不到的是调用方。写入方 checkWorkActivity 在现行流水线里没有门禁会调用：门禁表只剩
// task-implement（自动）和 task-complete（非自动，且是最后一道），而这项检查只对
// 「非自动、且不是最后一道」的门禁运行。所以没有可以端到端演练的入口；这里守的是写入方
// 与判定之间不漂移，对读旧数据一直有意义。
func TestWorkActivityEscapeRowStaysRhythm(t *testing.T) {
	// 隔离外部环境：不清掉的话，终端里恰好导出的 FORGE_WORK_ACTIVITY 会让「任务级豁免」
	// 那一行走环境变量的路径。
	t.Setenv(envWorkActivity, "")
	for _, tc := range []struct {
		name string
		open func(t *testing.T) *TaskState
	}{
		{"任务级豁免", func(t *testing.T) *TaskState {
			return &TaskState{TaskRef: "feat/rhythm-drift",
				Overrides: TaskOverrides{WorkActivity: "disable"}}
		}},
		{"环境变量", func(t *testing.T) *TaskState {
			t.Setenv(envWorkActivity, "disable")
			return &TaskState{TaskRef: "feat/rhythm-drift"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			state := tc.open(t)
			if err := checkWorkActivity(root, GateImplement, state); err != nil {
				t.Fatalf("豁免打开时工作节奏检查应放行，actual: %v", err)
			}

			entries, err := checklog.LoadForTask(root, state.TaskRef)
			if err != nil {
				t.Fatal(err)
			}
			var rows []checklog.Entry
			for _, e := range entries {
				if e.Check == checklog.CheckEscapeHatch {
					rows = append(rows, e)
				}
			}
			if len(rows) != 1 {
				t.Fatalf("应恰好写一条工作节奏的逃生记录，得到 %d 条", len(rows))
			}
			// 加一条验收实跑，让任务在没有逃生时本来就是 Strong。
			entries = append(entries, checklog.Entry{Check: checklog.CheckName("acceptance"), Source: checklog.EvidenceDeterministic,
				TaskRef: state.TaskRef, Checked: true, Passed: true})
			ec := checklog.BuildEvidenceChain(entries, state.TaskRef)
			if ec.UsedEscapeHatch {
				t.Errorf("工作节奏的逃生是节奏类，不应置 UsedEscapeHatch（会把它当成验证类降档）。写入的记录是: %q", rows[0].Detail)
			}
			if got := ec.Strength(); got != checklog.Strong {
				t.Errorf("工作节奏逃生不应降档，得到 %v。写入的记录是: %q", got, rows[0].Detail)
			}
		})
	}
}
