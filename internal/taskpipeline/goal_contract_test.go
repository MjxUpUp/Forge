package taskpipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

func GoalHashForTest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writeGoal(t *testing.T, root, body string) string {
	t.Helper()
	rel := filepath.Join("spec", "changes", "demo", "goal.md")
	abs := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(rel)
}

func TestCheckGoalContract_NoContractIsAdvisory(t *testing.T) {
	root := t.TempDir()
	state := &TaskState{TaskRef: "feat/demo"}
	if block := checkGoalContract(root, state); block != nil {
		t.Fatalf("无契约应只 advisory，actual block: %+v", block)
	}
}

func TestCheckGoalContract_UnchangedPasses(t *testing.T) {
	root := t.TempDir()
	rel := writeGoal(t, root, "## Objective\n\nx\n")
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	state := &TaskState{
		TaskRef:      "feat/demo",
		GoalContract: &tasktypes.GoalContract{Path: rel, SHA256: GoalHashForTest(raw)},
	}
	if block := checkGoalContract(root, state); block != nil {
		t.Fatalf("契约未变应通过，actual: %+v", block)
	}
}

func TestCheckGoalContract_DriftBlocks(t *testing.T) {
	root := t.TempDir()
	rel := writeGoal(t, root, "## Objective\n\nx\n")
	state := &TaskState{
		TaskRef:      "feat/demo",
		GoalContract: &tasktypes.GoalContract{Path: rel, SHA256: GoalHashForTest([]byte("old"))},
	}
	block := checkGoalContract(root, state)
	if block == nil || block.Passed {
		t.Fatalf("内容变化应 BLOCKED，actual: %+v", block)
	}
	if block.GateID != GateImplement {
		t.Fatalf("gate = %q, want %q", block.GateID, GateImplement)
	}
}

func TestCheckGoalContract_DeletedFileBlocks(t *testing.T) {
	root := t.TempDir()
	state := &TaskState{
		TaskRef:      "feat/demo",
		GoalContract: &tasktypes.GoalContract{Path: "spec/changes/demo/goal.md", SHA256: "abc"},
	}
	block := checkGoalContract(root, state)
	if block == nil || block.Passed {
		t.Fatalf("契约文件被删应 BLOCKED，actual: %+v", block)
	}
}

// 目标契约阻断的逃生舱与拒绝文案（兼容承诺第二节第 1、3 条）。
//
// 这处阻断从引入的第一天起就是硬阻断，没有以 advisory 形态发布过，所以拒绝文案
// 按「首发即 blocked」声明，并指向承诺文档。
// 逃生舱是 per-task 的：`forge task override --goal-contract disable --reason "…"`。
// 与先失败证明的豁免一样只看任务设置、不支持环境变量——豁免必须带理由，是一个
// 需要留下说明的显式决定。
func TestGoalContract_EscapeAndBlockedWording(t *testing.T) {
	pinnedState := func(root, rel string, overrides tasktypes.TaskOverrides) *TaskState {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return &TaskState{TaskRef: "feat/demo",
			GoalContract: &tasktypes.GoalContract{Path: rel, SHA256: GoalHashForTest(raw)},
			Overrides:    overrides}
	}

	t.Run("没有豁免时，被改过的契约仍然阻断，文案含首发声明", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		state := pinnedState(root, rel, tasktypes.TaskOverrides{})
		writeGoal(t, root, "## Objective\n\n改过了\n")
		block := checkGoalContract(root, state)
		if block == nil {
			t.Fatal("没有豁免时，被改过的契约应阻断")
		}
		for _, want := range []string{"首发即 blocked", "docs/design/compat-commitments.md", "--goal-contract disable"} {
			if !strings.Contains(block.Message, want) {
				t.Errorf("拒绝文案应包含 %q\n 得到: %q", want, block.Message)
			}
		}
	})

	t.Run("有豁免时放行，并写一条带理由的逃生舱记录", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		state := pinnedState(root, rel, tasktypes.TaskOverrides{
			GoalContract: "disable", GoalContractReason: "目标在开工后经人确认修订"})
		writeGoal(t, root, "## Objective\n\n改过了\n")
		if block := checkGoalContract(root, state); block != nil {
			t.Fatalf("已豁免时应放行，actual: %+v", block)
		}
		entries, err := checklog.LoadForTask(root, state.TaskRef)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, e := range entries {
			if e.Check == checklog.CheckEscapeHatch && checklog.EscapeGateOf(&e) == EscapeGateGoalContract {
				found = true
				if !strings.Contains(e.Detail, state.Overrides.GoalContractReason) {
					t.Errorf("逃生舱记录应带上理由，actual: %q", e.Detail)
				}
			}
		}
		if !found {
			t.Error("已豁免时应写一条 goal-contract 的逃生舱记录")
		}
	})

	t.Run("豁免同样适用于契约读不到", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		state := pinnedState(root, rel, tasktypes.TaskOverrides{
			GoalContract: "disable", GoalContractReason: "目标文件被有意删除并归并"})
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
		if block := checkGoalContract(root, state); block != nil {
			t.Fatalf("已豁免时契约读不到也应放行，actual: %+v", block)
		}
	})

	t.Run("契约读不到的拒绝文案也含首发声明", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		state := pinnedState(root, rel, tasktypes.TaskOverrides{})
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
		block := checkGoalContract(root, state)
		if block == nil {
			t.Fatal("没有豁免时契约读不到应阻断")
		}
		if !strings.Contains(block.Message, "首发即 blocked") {
			t.Errorf("拒绝文案应包含首发声明\n 得到: %q", block.Message)
		}
	})
}

// 评审指出的缺口，逐项钉住：路径不合法分支、证据强度封顶、逃生记录的元数据。
func TestGoalContract_ReviewGaps(t *testing.T) {
	t.Run("路径不合法：四种形态都拒绝，设了豁免也不放行、不留逃生记录", func(t *testing.T) {
		// 绝对路径按平台构造：Windows 上不带盘符的 \x.md 不算 IsAbs。
		absPath := filepath.ToSlash(filepath.Join(os.TempDir(), "outside.md"))
		if !filepath.IsAbs(absPath) {
			t.Fatalf("测试前提不成立：%q 不是绝对路径", absPath)
		}
		paths := []struct{ name, path string }{
			{"直接越界", "../outside.md"},
			{"化简后才越界", "spec/../../outside.md"},
			{"恰好是上级目录", ".."},
			{"绝对路径", absPath},
		}
		overrides := []struct {
			name string
			o    tasktypes.TaskOverrides
		}{
			{"没有豁免", tasktypes.TaskOverrides{}},
			{"设置了豁免", tasktypes.TaskOverrides{GoalContract: "disable", GoalContractReason: "r"}},
		}
		for _, p := range paths {
			for _, ov := range overrides {
				t.Run(p.name+"，"+ov.name, func(t *testing.T) {
					root := t.TempDir()
					state := &TaskState{TaskRef: "feat/bad-path", Overrides: ov.o,
						GoalContract: &tasktypes.GoalContract{Path: p.path, SHA256: "x"}}
					block := checkGoalContract(root, state)
					if block == nil {
						t.Fatal("路径不合法应阻断，却通过了")
					}
					for _, want := range []string{"首发即 blocked", "没有豁免"} {
						if !strings.Contains(block.Message, want) {
							t.Errorf("拒绝文案应包含 %q\n 得到: %q", want, block.Message)
						}
					}
					if strings.Contains(block.Message, "--goal-contract disable") {
						t.Errorf("这一处不接受豁免，文案不应让人去设置豁免\n 得到: %q", block.Message)
					}
					// 这一处不接受豁免：拒绝的同时不应留下逃生舱记录。
					entries, err := checklog.LoadForTask(root, state.TaskRef)
					if err != nil {
						t.Fatal(err)
					}
					for _, e := range entries {
						if e.Check == checklog.CheckEscapeHatch {
							t.Fatalf("路径不合法不接受豁免，不应留下逃生舱记录：%q", e.Detail)
						}
					}
				})
			}
		}
	})

	// 反方向：守卫看的是化简后的结果，仓内含 .. 的合法路径不能被误拒。
	t.Run("仓内含 .. 的路径不算不合法", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		state := &TaskState{TaskRef: "feat/dots",
			GoalContract: &tasktypes.GoalContract{Path: "spec/changes/unused/../demo/goal.md", SHA256: GoalHashForTest(raw)}}
		if block := checkGoalContract(root, state); block != nil {
			t.Fatalf("化简后仍在仓内的路径不应被当成不合法，actual: %+v", block)
		}
	})

	t.Run("只有豁免标志、没有理由的任务状态不放行", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		state := &TaskState{TaskRef: "feat/noreason",
			GoalContract: &tasktypes.GoalContract{Path: rel, SHA256: GoalHashForTest(raw)},
			Overrides:    tasktypes.TaskOverrides{GoalContract: "disable"}}
		writeGoal(t, root, "## Objective\n\n改过了\n")
		if block := checkGoalContract(root, state); block == nil {
			t.Fatal("没有理由的豁免不应生效")
		}
		entries, err := checklog.LoadForTask(root, state.TaskRef)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Check == checklog.CheckEscapeHatch {
				t.Fatal("没有理由的豁免不应留下逃生舱记录")
			}
		}
	})

	t.Run("豁免放行后证据强度被封顶为 Weak，逃生记录的元数据齐全", func(t *testing.T) {
		root := t.TempDir()
		rel := writeGoal(t, root, "## Objective\n\nx\n")
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		state := &TaskState{TaskRef: "feat/cap",
			GoalContract: &tasktypes.GoalContract{Path: rel, SHA256: GoalHashForTest(raw)},
			Overrides:    tasktypes.TaskOverrides{GoalContract: "disable", GoalContractReason: "目标在开工后经人确认修订"}}
		writeGoal(t, root, "## Objective\n\n改过了\n")
		if block := checkGoalContract(root, state); block != nil {
			t.Fatalf("已豁免时应放行，actual: %+v", block)
		}
		entries, err := checklog.LoadForTask(root, state.TaskRef)
		if err != nil {
			t.Fatal(err)
		}
		// 加一条验收实跑，让任务在没有逃生时本来就是 Strong——封顶只可能来自逃生舱记录。
		entries = append(entries, checklog.Entry{Check: checklog.CheckName("acceptance"), Source: checklog.EvidenceDeterministic,
			TaskRef: state.TaskRef, Checked: true, Passed: true})
		ec := checklog.BuildEvidenceChain(entries, state.TaskRef)
		if !ec.UsedEscapeHatch || ec.Strength() != checklog.Weak {
			t.Errorf("豁免放行后证据强度应被封顶为 Weak，得到 usedEscape=%v strength=%v", ec.UsedEscapeHatch, ec.Strength())
		}
		var sawRow bool
		for _, e := range entries {
			if e.Check != checklog.CheckEscapeHatch {
				continue
			}
			sawRow = true
			if got := checklog.EscapeReasonOf(&e); got != checklog.EscapeReasonOverride {
				t.Errorf("逃生记录的原因应是任务级豁免，得到 %q", got)
			}
			if got := e.Meta["escape.owner"]; got != state.TaskRef {
				t.Errorf("逃生记录的归属应是任务 ref，得到 %q", got)
			}
		}
		if !sawRow {
			t.Fatal("应有逃生舱记录")
		}
	})
}
