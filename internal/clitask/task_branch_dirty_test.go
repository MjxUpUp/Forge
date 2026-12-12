package clitask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func currentBranch(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(gitOutput(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
}

// initRepoForBranchTest 建一个已提交、已 forge change init 的仓库，返回目录与初始分支名。
func initRepoForBranchTest(t *testing.T) (dir, base string) {
	t.Helper()
	t.Setenv(`FORGE_DATA_HOME`, t.TempDir())
	t.Setenv(`HOME`, t.TempDir())
	dir = t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "config", "user.name", "t")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	if out, errs, code := runForge(t, dir, "change", "init"); code != 0 {
		t.Fatalf("change init: %s %s", out, errs)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "init")
	return dir, currentBranch(t, dir)
}

// --branch 会用 git checkout -b 把当前检出切到新分支。工作树里有未提交的改动时，
// git 会把这些改动原样带到新分支上——使用者以为它们还在 main 上，实际已经跟着
// 切换过去了。这时不能悄悄切：任务照常登记，分支保持不动，并说清楚为什么没切、
// 想要独立分支该怎么做。
//
// TestTaskStartBranchDoesNotSwitchDirtyTree 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestTaskStartBranchDoesNotSwitchDirtyTree(t *testing.T) {
	dir, base := initRepoForBranchTest(t)

	// 一个未提交的改动。
	if err := os.WriteFile(filepath.Join(dir, "uncommitted.txt"), []byte("main 上的改动\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/dirty", "--branch",
		"--accept", "true ::", "--red-first-waived", "测试 --branch 在工作树不干净时的行为")
	if code != 0 {
		t.Fatalf("工作树不干净时任务仍应能登记，code=%d out=%s %s", code, out, errs)
	}
	if got := currentBranch(t, dir); got != base {
		t.Errorf("工作树不干净时不应切换分支：仍在 %s，实际切到了 %s", base, got)
	}
	for _, want := range []string{"未提交", "没有切换分支", "--worktree"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出应说明 %q，得到：%s", want, out)
		}
	}
	// 改动还留在原地，没有被带去别的分支。
	if _, err := os.Stat(filepath.Join(dir, "uncommitted.txt")); err != nil {
		t.Errorf("未提交的改动应原样保留：%v", err)
	}
}

// 工作树干净时照常切分支——原有行为不变。
func TestTaskStartBranchSwitchesCleanTree(t *testing.T) {
	dir, _ := initRepoForBranchTest(t)

	out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/clean", "--branch",
		"--accept", "true ::", "--red-first-waived", "测试 --branch 在工作树干净时的行为")
	if code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}
	if got := currentBranch(t, dir); got != "feat/clean" {
		t.Errorf("工作树干净时应切到任务分支 feat/clean，实际在 %s", got)
	}
	if strings.Contains(out, "没有切换分支") {
		t.Errorf("工作树干净时确实切了分支，输出里不应说没切：%s", out)
	}
}
