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

// initRepoForBranchTest 建一个已提交、已 forge change init 的仓库（初始分支名显式指定为 main，
// 不依赖 git 的默认设置），返回目录与初始分支名。
func initRepoForBranchTest(t *testing.T) (dir, base string) {
	t.Helper()
	t.Setenv(`FORGE_DATA_HOME`, t.TempDir())
	t.Setenv(`HOME`, t.TempDir())
	dir = t.TempDir()
	runGit(t, dir, "init", "-b", "main")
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

// startWithBranch 在 dir 里执行带 --branch 的 task start，返回输出与退出码。
func startWithBranch(t *testing.T, dir, ref string) (string, int) {
	t.Helper()
	out, errs, code := runForge(t, dir, "task", "start", "--ref", ref, "--branch",
		"--accept", "true ::", "--red-first-waived", "测试 --branch 在工作树不干净时的行为")
	_ = errs
	return out, code
}

// --branch 的实现是 git checkout -b。工作树里有未提交的改动时，git 会把这些改动原样带到
// 新分支上——使用者以为它们还在 main 上，实际已经跟着切换过去了。所以工作树不干净时
// 不能建分支。这里选择直接拒绝，而不是把任务降级登记在 main 上：使用者明确要求了分支，
// 悄悄换成「任务在 main 上」会让人在不知情的情况下把提交做到 main 上。
//
// TestTaskStartBranchRefusesDirtyTree 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestTaskStartBranchRefusesDirtyTree(t *testing.T) {
	dir, base := initRepoForBranchTest(t)

	// 一个未提交的新文件。
	if err := os.WriteFile(filepath.Join(dir, "uncommitted.txt"), []byte("main 上的改动\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := startWithBranch(t, dir, "feat/dirty")
	if code == 0 {
		t.Fatalf("工作树不干净时不应建分支，命令应被拒绝，输出：%s", out)
	}
	if got := currentBranch(t, dir); got != base {
		t.Errorf("工作树不干净时不应切换分支：仍在 %s，实际切到了 %s", base, got)
	}
	for _, want := range []string{"未提交", "--worktree"} {
		if !strings.Contains(out, want) {
			t.Errorf("拒绝文案应包含 %q，得到：%s", want, out)
		}
	}
	// 拒绝发生在任何状态写入之前：任务没有被登记。登记了的话，随后不带 --branch 的
	// 命令会把它当成进行中的任务。
	if _, _, code := runForge(t, dir, "task", "gate", "task-implement", "--ref", "feat/dirty"); code == 0 {
		t.Errorf("被拒绝的 task start 不应留下任务状态")
	}
}

// 被跟踪文件的改动、只暂存未提交的改动，都算未提交——都会被 checkout -b 带走。
func TestTaskStartBranchDirtyMeansTrackedAndStagedToo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{"被跟踪文件有改动", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# 改过了\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"只暂存未提交", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, dir, "add", "staged.txt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := initRepoForBranchTest(t)
			tc.setup(t, dir)
			if out, code := startWithBranch(t, dir, "feat/dirty"); code == 0 {
				t.Fatalf("这种形态的未提交改动也应被拒绝，输出：%s", out)
			}
			if got := currentBranch(t, dir); got != base {
				t.Errorf("不应切换分支：仍在 %s，实际切到了 %s", base, got)
			}
		})
	}
}

// 工作树干净时照常建分支并切过去——原有行为不变。
func TestTaskStartBranchSwitchesCleanTree(t *testing.T) {
	dir, _ := initRepoForBranchTest(t)

	out, code := startWithBranch(t, dir, "feat/clean")
	if code != 0 {
		t.Fatalf("工作树干净时 task start --branch 应成功，输出：%s", out)
	}
	if got := currentBranch(t, dir); got != "feat/clean" {
		t.Errorf("工作树干净时应切到任务分支 feat/clean，实际在 %s", got)
	}
}

// 拒绝文案里写的出路必须真的走得通——第一版文案里的「暂存后重跑」就走不通。
func TestTaskStartBranchRefusalExitsWork(t *testing.T) {

	// 出路①：提交这些改动后重跑。
	t.Run("提交后重跑", func(t *testing.T) {
		dir, _ := initRepoForBranchTest(t)
		if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, code := startWithBranch(t, dir, "feat/exit-commit"); code == 0 {
			t.Fatal("前置：工作树不干净时应被拒绝")
		}
		runGit(t, dir, "add", "wip.txt")
		runGit(t, dir, "commit", "-qm", "wip")
		if out, code := startWithBranch(t, dir, "feat/exit-commit"); code != 0 {
			t.Fatalf("提交之后重跑应成功，输出：%s", out)
		}
		if got := currentBranch(t, dir); got != "feat/exit-commit" {
			t.Errorf("应切到任务分支，实际在 %s", got)
		}
	})

	// 出路②：git stash -u 收走改动（含未跟踪的文件）。
	t.Run("stash -u 后重跑", func(t *testing.T) {
		dir, _ := initRepoForBranchTest(t)
		if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "stash", "-u")
		if out, code := startWithBranch(t, dir, "feat/exit-stash"); code != 0 {
			t.Fatalf("git stash -u 之后重跑应成功，输出：%s", out)
		}
		if got := currentBranch(t, dir); got != "feat/exit-stash" {
			t.Errorf("应切到任务分支，实际在 %s", got)
		}
		// 文案说「结束后 git stash pop」：收走的改动要能恢复，而且是切到任务分支之后恢复。
		runGit(t, dir, "stash", "pop")
		if _, err := os.Stat(filepath.Join(dir, "wip.txt")); err != nil {
			t.Errorf("git stash pop 之后，之前收走的改动应恢复：%v", err)
		}
	})

	// 出路③：不带 --change 时，--worktree 在不干净的工作树上可以直接用，当前检出不动。
	t.Run("不带 --change 时改用 --worktree", func(t *testing.T) {
		dir, base := initRepoForBranchTest(t)
		if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/exit-wt", "--worktree",
			"--wt-dir", filepath.Join(dir, "..", "g25-wt-exit"), "--accept", "true ::", "--red-first-waived", "测试 --worktree 这条出路")
		if code != 0 {
			t.Fatalf("--worktree 应能在不干净的工作树上开工，输出：%s %s", out, errs)
		}
		if got := currentBranch(t, dir); got != base {
			t.Errorf("--worktree 不应动当前检出：仍在 %s，实际在 %s", base, got)
		}
	})

	// 文案里说「不带 -u 的 git stash 不行」——这一条也要是真的：
	// 它们如果变得能通过，就说明检查放松了，未提交的改动会被带到新分支上。
	t.Run("不带 -u 的 stash 确实不行", func(t *testing.T) {
		dir, _ := initRepoForBranchTest(t)
		if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "stash")
		if _, code := startWithBranch(t, dir, "feat/exit-plain-stash"); code == 0 {
			t.Error("不带 -u 的 git stash 不会收走未跟踪文件，重跑仍应被拒绝")
		}
	})
}
