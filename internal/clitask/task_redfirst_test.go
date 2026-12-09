package clitask

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

func redFirstHead(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestCheckRedFirst 钉住 red-first-evidence 的完成侧校验：没有红快照就没有
// 「测试先行」的机械证据；红记录必须是当前历史的祖先；同一 Run 必须随后转绿。
func TestRedAttempts_CheckRedFirst(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")
	head := redFirstHead(t, dir)

	green := func() *tasktypes.TaskState {
		return &tasktypes.TaskState{
			TaskRef:    "feat/x",
			Acceptance: []tasktypes.AcceptanceCriterion{{Run: "true", Passed: true}},
			HeadCommit: head,
		}
	}

	t.Run("没有红声明时不受约束", func(t *testing.T) {
		// 红先绿是声明式事实：没登记 --accept-red 不因缺证据被拦（否则文档/重构
		// 类任务被迫编造红灯）。缺证据由 report 的「未登记」披露。
		if err := CheckRedFirst(dir, green()); err != nil {
			t.Fatalf("没有 --accept-red 声明不应被拦: %v", err)
		}
	})

	t.Run("allow-green 放行", func(t *testing.T) {
		s := green()
		s.AllowGreen = true
		if err := CheckRedFirst(dir, s); err != nil {
			t.Fatalf("--allow-green 应放行: %v", err)
		}
	})

	t.Run("红记录的 head 必须等于开工时刻", func(t *testing.T) {
		// 事后补拍最容易的形态：把红快照的 head 指向别处。红快照必须绑定开工
		// 那一刻的 HeadCommit，否则「开工时是红的」无从证明（review-rfe-1 P3-a：
		// 此前这条校验没有测试，删掉它没有任何测试变红）。
		s := green()
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Head: "deadbeef", At: time.Now().UTC().Format(time.RFC3339)}}
		err := CheckRedFirst(dir, s)
		if err == nil || !strings.Contains(err.Error(), "未绑定开工时刻") {
			t.Fatalf("红记录 head 与开工 head 不一致必须被拒, got %v", err)
		}
	})

	t.Run("红且已转绿放行", func(t *testing.T) {
		s := green()
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Head: head, At: time.Now().UTC().Format(time.RFC3339)}}
		if err := CheckRedFirst(dir, s); err != nil {
			t.Fatalf("红→绿应放行: %v", err)
		}
	})

	t.Run("红但未转绿拒绝", func(t *testing.T) {
		s := green()
		s.Acceptance[0].Passed = false
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Head: head, At: time.Now().UTC().Format(time.RFC3339)}}
		err := CheckRedFirst(dir, s)
		if err == nil || !strings.Contains(err.Error(), "未闭合") {
			t.Fatalf("红但没转绿必须拒绝, got %v", err)
		}
	})

	t.Run("开工即全绿拒绝", func(t *testing.T) {
		s := green()
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 0, Head: head, At: time.Now().UTC().Format(time.RFC3339)}}
		err := CheckRedFirst(dir, s)
		if err == nil || !strings.Contains(err.Error(), "先失败证明缺失") {
			t.Fatalf("开工即全绿必须拒绝, got %v", err)
		}
	})

	t.Run("红记录来自改写掉的历史拒绝", func(t *testing.T) {
		s := green()
		// HeadCommit 与红记录 head 相同，才会走到祖先校验；否则先被「未绑定开工时刻」拦。
		s.HeadCommit = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Head: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", At: time.Now().UTC().Format(time.RFC3339)}}
		err := CheckRedFirst(dir, s)
		if err == nil || !strings.Contains(err.Error(), "不在当前分支历史里") {
			t.Fatalf("非祖先红记录必须拒绝, got %v", err)
		}
	})
}

// TestRequireCriteriaForChange 钉住 F1：带 --change 的任务必须在开工时就有判据；
// --allow-empty-criteria 是显式留痕例外。
func TestTaskStart_ChangeRequiresCriteria(t *testing.T) {
	one := []tasktypes.AcceptanceCriterion{{Run: "go build ./..."}}

	if err := requireCriteriaForChange("", nil, false, &tasktypes.TaskState{}); err != nil {
		t.Fatalf("无 --change 不应受 F1 约束: %v", err)
	}
	if err := requireCriteriaForChange("c1", one, false, &tasktypes.TaskState{}); err != nil {
		t.Fatalf("有判据应放行: %v", err)
	}
	s := &tasktypes.TaskState{}
	err := requireCriteriaForChange("c1", nil, false, s)
	if err == nil || !strings.Contains(err.Error(), "至少登记一条验收判据") {
		t.Fatalf("带 --change 零判据必须拒绝, got %v", err)
	}
	if s.AllowEmptyCriteria {
		t.Error("被拒绝时不得置位 allow_empty_criteria")
	}
	s2 := &tasktypes.TaskState{}
	if err := requireCriteriaForChange("c1", nil, true, s2); err != nil {
		t.Fatalf("--allow-empty-criteria 应放行: %v", err)
	}
	if !s2.AllowEmptyCriteria {
		t.Error("留痕例外必须写进任务状态（report 要能看见）")
	}
}

// gitHeadForTest 取当前 HEAD（测试里只用来造红快照的祖先校验）。
func gitHeadForTest(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestTaskComplete_RedFirst 钉住 task complete 的红先绿前置：红判据必须已经在同一
// 命令上转绿；开工即全绿的判据要么拒绝，要么 --allow-green 显式留痕。
func TestTaskComplete_RedFirst(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	head := gitHeadForTest(t, dir)

	green := func() *tasktypes.TaskState {
		return &tasktypes.TaskState{
			Acceptance:  []tasktypes.AcceptanceCriterion{{Run: "test -f f.txt", Passed: true}},
			HeadCommit:  head,
			RedAttempts: []tasktypes.RedAttempt{{Run: "test -f f.txt", Exit: 1, Head: head}},
		}
	}
	if err := CheckRedFirst(dir, green()); err != nil {
		t.Fatalf("红→绿闭环应放行: %v", err)
	}

	onlyGreen := green()
	onlyGreen.RedAttempts[0].Exit = 0
	if err := CheckRedFirst(dir, onlyGreen); err == nil {
		t.Fatal("开工即全绿的判据必须拒绝")
	} else if !strings.Contains(err.Error(), "先失败证明缺失") {
		t.Fatalf("拒绝文案不对: %v", err)
	}
	onlyGreen.AllowGreen = true
	if err := CheckRedFirst(dir, onlyGreen); err != nil {
		t.Fatalf("--allow-green 留痕后应放行: %v", err)
	}
}

// TestTaskComplete_RedFirstBlocks 走 CLI 路径：红判据一直没转绿时 `task complete`
// 必须被拒（review-rfe-1 P1-a 当初就是「检查没接线，测试直调函数」漏掉的）。
func TestTaskComplete_RedFirstBlocks(t *testing.T) {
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

	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/unclosed", "--branch",
		"--accept", "test -f f.txt ::", "--accept-red", "test -f never.txt"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "feat: f")
	for _, args := range [][]string{
		{"task", "gate", "task-implement"},
		{"task", "verify-acceptance"},
		{"review", "pass", "--ref", "feat/unclosed", "--reviewer", "rev-unclosed", "--score", "80", "--criteria-reviewed", "0"},
		{"task", "gate", "task-complete"},
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}
	out, errs, code := runForge(t, dir, "task", "complete")
	if code == 0 {
		t.Fatalf("红判据未转绿时 task complete 应被拒，却通过了: %s", out)
	}
	if !strings.Contains(out+errs, "未闭合") {
		t.Fatalf("拒绝理由应含「未闭合」: %s %s", out, errs)
	}
}

// TestRedAttempts_GoTestNormalized 钉住 go test 的 -v 归一化：task start 会把带
// expected 的 `go test …` 改写成 `go test -v …`，而 --accept-red 原样记录；
// 不归一化就会在 complete 处永久死锁（review-rfe-1 P1-c 实证）。
func TestRedAttempts_GoTestNormalized(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	head := gitHeadForTest(t, dir)

	s := &tasktypes.TaskState{
		Acceptance:  []tasktypes.AcceptanceCriterion{{Run: "go test -v ./...", Passed: true}},
		HeadCommit:  head,
		RedAttempts: []tasktypes.RedAttempt{{Run: "go test ./...", Exit: 1, Head: head}},
	}
	if err := CheckRedFirst(dir, s); err != nil {
		t.Fatalf("go test 判据按 -v 归一化后应视为同一 run: %v", err)
	}
}

// TestReportEscapeHatch_ZeroCriteria 钉住逃生舱留痕在「零判据 + 零红记录」时仍披露。
func TestReportEscapeHatch_ZeroCriteria(t *testing.T) {
	s := &tasktypes.TaskState{AllowEmptyCriteria: true}
	rep, _ := buildTaskReport("/repo", s)
	if !strings.Contains(rep.RedFirstLine, "--allow-empty-criteria 留痕") {
		t.Fatalf("零判据任务的交付单必须披露留痕, got %q", rep.RedFirstLine)
	}
}

// TestRedAttempts_BackdatedCommits：红快照只能由 task start 当场拍下。若任务开工
// 之后混进了「提交时间早于开工时间」的提交，说明红快照是事后 checkout 回基线补拍的，
// 必须拒绝（review-rfe-1 P2-a）。
func TestRedAttempts_BackdatedCommits(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	start := gitHeadForTest(t, dir)
	started := time.Now().UTC()

	cmd := exec.Command("git", "commit", "--allow-empty", "-m", "backdated")
	cmd.Dir = dir
	// 提交时间早于开工时间 10 分钟：这是「先开工、再回补一个假红」的典型形态。
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_DATE="+started.Add(-10*time.Minute).Format(time.RFC3339),
		"GIT_COMMITTER_DATE="+started.Add(-10*time.Minute).Format(time.RFC3339),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("backdated commit: %v %s", err, out)
	}

	s := &tasktypes.TaskState{
		Acceptance:  []tasktypes.AcceptanceCriterion{{Run: "true", Passed: true}},
		HeadCommit:  start,
		StartedAt:   started,
		RedAttempts: []tasktypes.RedAttempt{{Run: "true", Exit: 1, Head: start, At: started.Format(time.RFC3339)}},
	}
	err := CheckRedFirst(dir, s)
	if err == nil || !strings.Contains(err.Error(), "可疑") {
		t.Fatalf("开工后出现早于开工时间的提交必须报可疑, got %v", err)
	}
}

// TestRedAttempts_RedMustReachTheTest 钉住「先失败证明」的失败原因：红记录的退出码非零
// 只说明命令失败了，不说明测试跑过并断言失败。命令因为找不到模块、找不到文件而没有
// 跑到任何测试时，这条记录证明不了「新行为先失败过」（JustForMe 取证：61 条红记录里
// 39 条的目标测试文件在登记时还不存在）。识别不出的输出保持放行——别的工具也有
// 非零退出码，这里只拦有明确特征的输出。
func TestRedAttempts_RedMustReachTheTest(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")
	head := redFirstHead(t, dir)

	// state 模拟 task start 登记后的记录：NoTestRan 在完整输出上判定，Output 是截断后
	// 保存下来的那一份。
	state := func(run, output string) *tasktypes.TaskState {
		return &tasktypes.TaskState{
			TaskRef:    "feat/x",
			Acceptance: []tasktypes.AcceptanceCriterion{{Run: run, Passed: true}},
			HeadCommit: head,
			RedAttempts: []tasktypes.RedAttempt{{
				Run: run, Exit: 1, Head: head, Output: truncatePreflightOutput(output),
				NoTestRan: redNeverReachedTestOnFullOutput(output),
				At:        time.Now().UTC().Format(time.RFC3339),
			}},
		}
	}

	// 输出取自真实运行。Node 找不到测试文件时只打印一行 Could not find '…'——这是
	// JustForMe 红记录里最常见的形态；ERR_MODULE_NOT_FOUND 是测试文件存在、但它引用的
	// 模块不存在时的形态。Go 的 [setup failed] 是包路径不存在时的实跑输出（测试文件
	// 还不存在时 go test 退出码为 0，已由「开工时已通过」那条检查拦下，不在这里处理）。
	rejected := []struct{ name, run, output string }{
		{
			"Node 找不到测试文件",
			"node --test src/server/ask-user.test.ts",
			"Could not find 'src/server/ask-user.test.ts'",
		},
		{
			"Go 包路径不存在",
			"go test ./internal/nodir -run TestNew",
			"# ./internal/nodir\nstat /repo/internal/nodir: directory not found\nFAIL\t./internal/nodir [setup failed]",
		},
		{
			"Node 测试引用了不存在的模块",
			"node --test src/server/ids.test.ts",
			"node:internal/modules/esm/resolve:272\nError [ERR_MODULE_NOT_FOUND]: Cannot find module '/repo/src/server/ids.ts'",
		},
	}
	for _, c := range rejected {
		t.Run(c.name, func(t *testing.T) {
			err := CheckRedFirst(dir, state(c.run, c.output))
			if err == nil || !strings.Contains(err.Error(), "没有跑到测试") {
				t.Fatalf("命令没有跑到测试的红记录必须被拒, got %v", err)
			}
		})
	}

	accepted := []struct{ name, run, output string }{
		{
			"Node 断言失败",
			"node --test src/server/ids.test.ts",
			"✖ ids are random (13.5ms)\nℹ tests 3\nℹ pass 0\nℹ fail 3",
		},
		{
			"Go 断言失败",
			"go test ./internal/x -v -run TestNew",
			"=== RUN   TestNew\n    x_test.go:5: not implemented\n--- FAIL: TestNew (0.00s)\nFAIL",
		},
		{
			"识别不出的输出",
			"some-other-tool --check",
			"some-other-tool: check failed with code 7",
		},
	}
	for _, c := range accepted {
		t.Run(c.name, func(t *testing.T) {
			if err := CheckRedFirst(dir, state(c.run, c.output)); err != nil {
				t.Fatalf("断言失败或识别不出的输出应放行, got %v", err)
			}
		})
	}
}

// TestRedNeverReachedTest 钉住识别范围的边界：只认有明确特征的输出，识别不出的一律
// 视为「跑到了测试」。放宽到模糊匹配会误伤别的工具的非零退出码。
func TestRedNeverReachedTest(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"Could not find 'src/a.test.ts'", "Node 报 Could not find"},
		{"Could not find 'src/a.test.ts'\n", "Node 报 Could not find"},
		{"Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts'", "Node 报 ERR_MODULE_NOT_FOUND"},
		{"Error: Cannot find module '/r/accept.mjs'", "Node 报 Cannot find module"},
		{"# ./internal/nodir\nstat /r/internal/nodir: directory not found\nFAIL\t./internal/nodir [setup failed]", "go test 报 [setup failed]"},
		{"✖ ids are random\nℹ tests 3\nℹ fail 3", ""},
		{"--- FAIL: TestNew (0.00s)\nFAIL", ""},
		{"", ""},
		{"some-other-tool: check failed with code 7", ""},
		// Go 的 [build failed] 有意不拦：分不清「测试引用了尚未实现的符号」和普通编译错误。
		{"./x_test.go:8:3: undefined: NewThing\nFAIL\t./x [build failed]", ""},
		// 测试跑了：输出多于一行，哪怕第一行是被测代码打印的同一句话。
		{"Could not find 'config.json' in /r\n✖ loads config\nℹ tests 1\nℹ fail 1", ""},
	}
	for _, c := range cases {
		if got := redNeverReachedTestOnFullOutput(c.out); got != c.want {
			t.Errorf("redNeverReachedTestOnFullOutput(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

// TestOldRedNeverReachedTest 钉住对旧记录的判断：本字段出现之前登记的红记录只能看到
// 截断到 300 字节、换行被换成空格的输出。在这种文本上分不清 Could not find '…' 是
// Node 的报错还是被测代码打印的日志，所以对旧记录不按它拦截，只认不依赖位置的形态。
func TestOldRedNeverReachedTest(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"Could not find 'src/a.test.ts'", ""},
		{"Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts' imported from /r/b.ts", "Node 报 ERR_MODULE_NOT_FOUND"},
		{"Error: Cannot find module '/r/accept.mjs' Require stack:", "Node 报 Cannot find module"},
		{"# ./internal/nodir FAIL ./internal/nodir [setup failed]", "go test 报 [setup failed]"},
		{"✖ ids are random ℹ tests 3 ℹ fail 3", ""},
	}
	for _, c := range cases {
		if got := oldRedNeverReachedTest(c.out); got != c.want {
			t.Errorf("oldRedNeverReachedTest(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

// TestRedNeverReachedTest_UsesFullOutputBeforeTruncating 钉住判断的依据：红记录只保存
// 截断后的输出（前 300 字节），「命令有没有跑到测试」必须在截断前的完整输出上判断。
//
// 两个真实形态（独立评审用实跑复现）：
//   - 一个真的断言失败的 Node 测试，在断言前先打印了一行 Could not find '…'；
//     完整输出里有测试框架的统计行，前 300 字节里没有。按截断后的输出判断会误拒。
//   - 测试引用了不存在的模块，且项目没有声明 "type":"module"：Node 先打印几行警告，
//     ERR_MODULE_NOT_FOUND 出现在第 547 字节，截断后消失。按截断后的输出判断会漏拒。
func TestRedNeverReachedTest_UsesFullOutputBeforeTruncating(t *testing.T) {
	warning := "Warning: MODULE_TYPELESS_PACKAGE_JSON. Module type of file:///repo/src/bad.test.js is not specified and it doesn't parse as CommonJS.\nReparsing as ES module because module syntax was detected. This incurs a performance overhead.\nTo eliminate this warning, add \"type\": \"module\" to package.json.\n"
	log := "Could not find 'forge.yaml' in /repo or any parent directory; using defaults\n"
	summary := "✖ new behaviour\nℹ tests 1\nℹ pass 0\nℹ fail 1"

	missing := warning + "Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/repo/src/missing.ts'\n" + summary
	saved := truncatePreflightOutput(missing)
	if strings.Contains(saved, "ERR_MODULE_NOT_FOUND") {
		t.Fatalf("测试样例的前提不成立：截断后的输出不应再含有特征, got %q", saved)
	}

	if why := redNeverReachedTestOnFullOutput(log + summary); why != "" {
		t.Fatalf("跑到测试并断言失败的记录不能被判为没有跑到测试, got %q", why)
	}
	if why := redNeverReachedTestOnFullOutput(missing); why == "" {
		t.Fatal("特征出现在 300 字节之后时，按完整输出必须能识别")
	}
}

// TestRedAttempts_NoTestRanField 钉住两件事：CheckRedFirst 以记录上的 NoTestRan 字段为准，
// 不受已保存输出被截断的影响；没有这个字段的旧记录走 oldRedNeverReachedTest。
func TestRedAttempts_NoTestRanField(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")
	head := redFirstHead(t, dir)

	state := func(a tasktypes.RedAttempt) *tasktypes.TaskState {
		a.Run, a.Exit, a.Head = "node --test src/a.test.ts", 1, head
		a.At = time.Now().UTC().Format(time.RFC3339)
		return &tasktypes.TaskState{
			TaskRef:     "feat/x",
			Acceptance:  []tasktypes.AcceptanceCriterion{{Run: a.Run, Passed: true}},
			HeadCommit:  head,
			RedAttempts: []tasktypes.RedAttempt{a},
		}
	}

	t.Run("字段说没跑到测试：已保存的输出看不出特征也拒绝", func(t *testing.T) {
		err := CheckRedFirst(dir, state(tasktypes.RedAttempt{
			Output:    "Warning: MODULE_TYPELESS_PACKAGE_JSON. Module type of file:///repo/src/bad.test.js is not specified and it do",
			NoTestRan: "Node 报 ERR_MODULE_NOT_FOUND",
		}))
		if err == nil || !strings.Contains(err.Error(), "没有跑到测试") {
			t.Fatalf("NoTestRan 非空时必须拒绝, got %v", err)
		}
	})

	t.Run("字段为空：即使已保存的输出以 Could not find 开头也放行", func(t *testing.T) {
		// 被测代码在断言前打印了一行日志，完整输出里有统计行，所以登记时判定为跑到了测试。
		if err := CheckRedFirst(dir, state(tasktypes.RedAttempt{
			Output: truncatePreflightOutput("Could not find 'forge.yaml' in /repo or any parent directory; using defaults\n✖ new behaviour\nℹ tests 1\nℹ fail 1"),
		})); err != nil {
			t.Fatalf("NoTestRan 为空时不能因为已保存输出的开头而拒绝, got %v", err)
		}
	})

	t.Run("旧记录没有字段：按已保存的输出判断", func(t *testing.T) {
		if err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: "Could not find 'src/a.test.ts'"})); err != nil {
			t.Fatalf("旧记录的 Could not find 分不清来源，应放行, got %v", err)
		}
		err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: "Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts'"}))
		if err == nil || !strings.Contains(err.Error(), "没有跑到测试") {
			t.Fatalf("旧记录里不依赖位置的特征仍应拒绝, got %v", err)
		}
	})
}

// TestRedAttempts_OtherFormsThatNeverReachedTest 钉住另外两类「没有跑到测试」的红记录，
// 样例取自 JustForMe 的真实记录：测试引用了模块里还不存在的导出（加载阶段就失败），
// 以及命令没有跑完（超时、命令为空、命令不存在，退出码 -1）。
func TestRedAttempts_OtherFormsThatNeverReachedTest(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")
	head := redFirstHead(t, dir)

	state := func(a tasktypes.RedAttempt) *tasktypes.TaskState {
		a.Run, a.Head = "node --test src/a.test.ts", head
		if a.Exit == 0 {
			a.Exit = 1
		}
		a.At = time.Now().UTC().Format(time.RFC3339)
		return &tasktypes.TaskState{
			TaskRef:     "feat/x",
			Acceptance:  []tasktypes.AcceptanceCriterion{{Run: a.Run, Passed: true}},
			HeadCommit:  head,
			RedAttempts: []tasktypes.RedAttempt{a},
		}
	}
	missingExport := "file:///r/src/a.test.ts:14\nSyntaxError: The requested module './lib.ts' does not provide an export named 'acceptanceItems'"

	t.Run("模块缺少导出：新记录和旧记录都拒绝", func(t *testing.T) {
		if why := redNeverReachedTestOnFullOutput(missingExport); why == "" {
			t.Fatal("完整输出必须识别出缺少导出")
		}
		if why := oldRedNeverReachedTest(truncatePreflightOutput(missingExport)); why == "" {
			t.Fatal("缺少导出的特征不依赖位置，旧记录也必须识别")
		}
		if err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: truncatePreflightOutput(missingExport)})); err == nil {
			t.Fatal("缺少导出的红记录必须被拒")
		}
	})

	t.Run("命令没有跑完：退出码 -1 拒绝", func(t *testing.T) {
		for _, out := range []string{"超时", "exec: \"no-such-tool\": executable file not found in $PATH", "empty command"} {
			err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Exit: -1, Output: out}))
			if err == nil || !strings.Contains(err.Error(), "没有跑完") {
				t.Fatalf("退出码 -1（%q）必须被拒, got %v", out, err)
			}
		}
	})
}
