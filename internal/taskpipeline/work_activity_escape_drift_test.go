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
func TestWorkActivityEscapeRowStaysRhythm(t *testing.T) {
	root := t.TempDir()
	state := &TaskState{TaskRef: "feat/rhythm-drift",
		Overrides: TaskOverrides{WorkActivity: "disable"}}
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
}
