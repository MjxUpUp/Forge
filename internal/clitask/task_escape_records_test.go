package clitask

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
)

// escapeRowGates 返回本任务 checklog 里逃生记录的 escape.gate 列表。
func escapeRowGates(t *testing.T, root, taskRef string) []string {
	t.Helper()
	entries, err := checklog.LoadForTask(root, taskRef)
	if err != nil {
		t.Fatal(err)
	}
	var gates []string
	for i := range entries {
		if entries[i].Check == checklog.CheckEscapeHatch {
			gates = append(gates, checklog.EscapeGateOf(&entries[i]))
		}
	}
	return gates
}

func hasGate(gates []string, want string) bool {
	for _, g := range gates {
		if g == want {
			return true
		}
	}
	return false
}

// --allow-green 真正豁免了「开工即通过」的红记录时，当场写一条 allow-green 逃生记录；
// 完成事实的逃生次数按记录条数计（触发了才算）。
func TestTaskStart_AllowGreenRecordsEscape(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "allow-green-escape")
	dir := t.TempDir()
	if out, _, code := runForge(t, dir, "init", "--mode", "medium"); code != 0 {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	out, _, code := runForge(t, dir, "task", "start", "--ref", "feat/ag", "--kind", "task",
		"--title", "allow-green 逃生记录", "--accept", "go version :: go version",
		"--accept-red", "go version", "--allow-green")
	if code != 0 {
		t.Fatalf("task start failed (%d): %s", code, out)
	}
	if gates := escapeRowGates(t, dir, "feat/ag"); !hasGate(gates, taskpipeline.EscapeGateAllowGreen) {
		t.Fatalf("--allow-green 真正豁免时应写一条 allow-green 逃生记录，实际 %v", gates)
	}
	st, err := taskpipeline.LoadTaskState(dir, "feat/ag")
	if err != nil {
		t.Fatal(err)
	}
	if ev := taskpipeline.BuildTaskEvidence(dir, st); ev.Escapes != 1 {
		t.Errorf("Escapes=%d，想要 1（allow-green 触发一次）", ev.Escapes)
	}
}

// --allow-green 只是传了开关、红命令其实正常失败（exit != 0）时没有豁免任何东西：
// 不写逃生记录，也不计入逃生次数。
func TestTaskStart_AllowGreenUnusedDoesNotRecordEscape(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "allow-green-unused")
	dir := t.TempDir()
	if out, _, code := runForge(t, dir, "init", "--mode", "medium"); code != 0 {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	out, _, code := runForge(t, dir, "task", "start", "--ref", "feat/ag2", "--kind", "task",
		"--title", "allow-green 未触发", "--accept", "go version :: go version",
		"--accept-red", "go test ./does-not-exist-pkg", "--allow-green")
	if code != 0 {
		t.Fatalf("task start failed (%d): %s", code, out)
	}
	if gates := escapeRowGates(t, dir, "feat/ag2"); len(gates) != 0 {
		t.Fatalf("红命令正常失败时 --allow-green 没有豁免任何门禁，不该写逃生记录，实际 %v", gates)
	}
}

// writeReadyChange 在仓库里建一个走到 ready 阶段的 change（goal/change/acceptance/clarify 填完）。
func writeReadyChange(t *testing.T, root, id string) {
	t.Helper()
	if out, _, code := runForge(t, root, "change", "new", id, "--title", "示例"); code != 0 {
		t.Fatalf("change new failed (%d): %s", code, out)
	}
	dir := filepath.Join(root, "spec", "changes", id)
	files := map[string]string{
		"goal.md": `# 目标

## Objective

示例。

## Out of Scope

无。

## Check

- 判据通过。
`,
		"change.md": `# 改动

- 示例。
`,
		"acceptance.md": "# 验收判据\n\n## 可执行判据\n\n```bash\ngo version\n```\n",
		"clarify.md": `# 澄清：边界与非目标

## 边界（做什么 / 不做什么）

示例。

## 非目标

无。

人确认：2026-12-24T00:00:00Z
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// --allow-empty-criteria 真正跳过了「带 --change 必须有判据」的拒绝时，当场写一条
// empty-criteria 逃生记录。
func TestTaskStart_AllowEmptyCriteriaRecordsEscape(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "empty-criteria-escape")
	dir := t.TempDir()
	if out, _, code := runForge(t, dir, "init", "--mode", "medium"); code != 0 {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	writeReadyChange(t, dir, "demo")
	out, _, code := runForge(t, dir, "task", "start", "--ref", "feat/ec", "--kind", "task",
		"--title", "空判据逃生记录", "--change", "demo", "--allow-empty-criteria")
	if code != 0 {
		t.Fatalf("task start failed (%d): %s", code, out)
	}
	if gates := escapeRowGates(t, dir, "feat/ec"); !hasGate(gates, taskpipeline.EscapeGateEmptyCriteria) {
		t.Fatalf("--allow-empty-criteria 真正跳过拒绝时应写一条 empty-criteria 逃生记录，实际 %v", gates)
	}
	st, err := taskpipeline.LoadTaskState(dir, "feat/ec")
	if err != nil {
		t.Fatal(err)
	}
	if ev := taskpipeline.BuildTaskEvidence(dir, st); ev.Escapes != 1 {
		t.Errorf("Escapes=%d，想要 1（empty-criteria 触发一次）", ev.Escapes)
	}
}

// --allow-empty-criteria 传了但任务本来就有判据：没有跳过任何拒绝，不写逃生记录。
func TestTaskStart_AllowEmptyCriteriaUnusedDoesNotRecordEscape(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "empty-criteria-unused")
	dir := t.TempDir()
	if out, _, code := runForge(t, dir, "init", "--mode", "medium"); code != 0 {
		t.Fatalf("init failed (%d): %s", code, out)
	}
	writeReadyChange(t, dir, "demo")
	out, _, code := runForge(t, dir, "task", "start", "--ref", "feat/ec2", "--kind", "task",
		"--title", "空判据未触发", "--change", "demo", "--accept", "go version :: go version", "--allow-empty-criteria")
	if code != 0 {
		t.Fatalf("task start failed (%d): %s", code, out)
	}
	if gates := escapeRowGates(t, dir, "feat/ec2"); len(gates) != 0 {
		t.Fatalf("有判据时 --allow-empty-criteria 没有跳过任何拒绝，不该写逃生记录，实际 %v", gates)
	}
}
