package clitask

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// redRanOutput 是一段「测试跑过并断言失败」的输出，供只关心其他规则（是否转绿、提交
// 时间、历史归属等）的测试构造红记录。红记录必须有输出：命令失败但没有任何输出会被
// 判定为无效（见 TestRedAttempts_EmptyOutputNeverReachedTest）。
const redRanOutput = "--- FAIL: TestNew (0.00s)\n    x_test.go:5: not implemented\nFAIL"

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
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Output: redRanOutput, Head: "deadbeef", At: time.Now().UTC().Format(time.RFC3339)}}
		err := CheckRedFirst(dir, s)
		if err == nil || !strings.Contains(err.Error(), "未绑定开工时刻") {
			t.Fatalf("红记录 head 与开工 head 不一致必须被拒, got %v", err)
		}
	})

	t.Run("红且已转绿放行", func(t *testing.T) {
		s := green()
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Output: redRanOutput, Head: head, At: time.Now().UTC().Format(time.RFC3339)}}
		if err := CheckRedFirst(dir, s); err != nil {
			t.Fatalf("红→绿应放行: %v", err)
		}
	})

	t.Run("红但未转绿拒绝", func(t *testing.T) {
		s := green()
		s.Acceptance[0].Passed = false
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Output: redRanOutput, Head: head, At: time.Now().UTC().Format(time.RFC3339)}}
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
		s.RedAttempts = []tasktypes.RedAttempt{{Run: "true", Exit: 1, Output: redRanOutput, Head: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", At: time.Now().UTC().Format(time.RFC3339)}}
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
			RedAttempts: []tasktypes.RedAttempt{{Run: "test -f f.txt", Exit: 1, Output: redRanOutput, Head: head}},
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

	// 红命令用测试程序的辅助进程：它输出一段内容并以 1 退出，所以登记的是一条有效的红
	// 记录（有输出）。验收判据指向一个永远不会出现的文件，这条红记录因此不会转绿。
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/unclosed", "--branch",
		"--accept", "test -f f.txt ::", "--accept-red", self+" -test.run=^redHelperTarget$ -- x assertion-failed"); code != 0 {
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
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}
	// 完成门禁与 task complete 同口径：红判据没有转绿，在门禁这一步就被拦住，理由是「未闭合」
	// （没有被豁免的记录，所以这一条拒绝与豁免无关）。
	out, errs, code := runForge(t, dir, "task", "gate", "task-complete")
	if code == 0 {
		t.Fatalf("红判据未转绿时完成门禁应被拒，却通过了: %s", out)
	}
	if !strings.Contains(out+errs, "未闭合") {
		t.Fatalf("完成门禁的拒绝理由应含「未闭合」: %s %s", out, errs)
	}
	// 门禁没过，任务不能完成：task complete 也拒绝。
	if out, _, code := runForge(t, dir, "task", "complete"); code == 0 {
		t.Fatalf("红判据未转绿时 task complete 应被拒，却通过了: %s", out)
	}
	// 红判据这一层的检查本身没有被削弱：直接调用检查函数，同样因为「未闭合」拒绝。
	state, err := taskpipeline.LoadTaskState(dir, "feat/unclosed")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckRedFirstReadOnly(dir, state); err == nil || !strings.Contains(err.Error(), "未闭合") {
		t.Fatalf("红判据未转绿时检查函数应拒绝，理由为「未闭合」, got %v", err)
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
		RedAttempts: []tasktypes.RedAttempt{{Run: "go test ./...", Exit: 1, Output: redRanOutput, Head: head}},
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
		RedAttempts: []tasktypes.RedAttempt{{Run: "true", Exit: 1, Output: redRanOutput, Head: start, At: started.Format(time.RFC3339)}},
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
				NoTestRan: redNeverReachedTestOnFullOutput(output), TestRanJudged: true,
				At: time.Now().UTC().Format(time.RFC3339),
			}},
		}
	}

	// 样例按真实输出的形态写成，路径做了简化，不是逐字照抄：
	//   - Could not find '…'：Node 找不到测试文件时只打印这一行，是 JustForMe 红记录里
	//     最常见的形态。
	//   - ERR_MODULE_NOT_FOUND：测试文件存在、但它引用的模块不存在时的形态。
	//   - [setup failed]：包路径不存在时 go test 的输出（测试文件还不存在时 go test
	//     退出码为 0，已由「开工时已通过」那条检查拦下，不在这里处理）。
	// 涉及真实输出细节的判定另有测试，用的是逐字照抄的输出：
	// TestRedNeverReachedTest_MixedRunIsNotRejected 的样例取自 Node v24.22.1。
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
		{"Could not find 'src/a.test.ts'", "Node 找不到测试文件，这条命令没有运行任何测试"},
		{"Could not find 'src/a.test.ts'\n", "Node 找不到测试文件，这条命令没有运行任何测试"},
		{"Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts'", "Node 加载测试时找不到需要的模块，没有运行任何测试"},
		{"Error: Cannot find module '/r/accept.mjs'", "Node 加载测试时找不到需要的模块，没有运行任何测试"},
		{"# ./internal/nodir\nstat /r/internal/nodir: directory not found\nFAIL\t./internal/nodir [setup failed]", "go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试"},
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
// 截断到 300 字节、换行被换成空格的输出。在这种文本上，后面还跟着其他内容的
// Could not find '…' 分不清是 Node 的报错还是被测代码打印的日志，不拦；但整段保存下来的
// 输出就是这一行时可以确定是 Node 的报错（测试一旦跑过，输出里还会有测试框架的行），
// 这种要拦。
func TestOldRedNeverReachedTest(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"Could not find 'src/a.test.ts'", "Node 找不到测试文件，这条命令没有运行任何测试"},
		{"Could not find 'src/a.test.ts' ", "Node 找不到测试文件，这条命令没有运行任何测试"},
		// 后面还有内容：可能是一行日志后面跟着测试输出，不拦。
		{"Could not find 'config.json' in /r ✖ loads config ℹ tests 1 ℹ fail 1", ""},
		{"Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts' imported from /r/b.ts", "Node 加载测试时找不到需要的模块，没有运行任何测试"},
		{"Error: Cannot find module '/r/accept.mjs' Require stack:", "Node 加载测试时找不到需要的模块，没有运行任何测试"},
		{"# ./internal/nodir FAIL ./internal/nodir [setup failed]", "go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试"},
		{"✖ ids are random ℹ tests 3 ℹ fail 3", ""},
	}
	for _, c := range cases {
		if got := taskpipeline.OldRedNeverReachedTest(c.out); got != c.want {
			t.Errorf("taskpipeline.OldRedNeverReachedTest(%q) = %q, want %q", c.out, got, c.want)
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
// 不受已保存输出被截断的影响；没有这个字段的旧记录走 taskpipeline.OldRedNeverReachedTest。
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
			Output:        "Warning: MODULE_TYPELESS_PACKAGE_JSON. Module type of file:///repo/src/bad.test.js is not specified and it do",
			NoTestRan:     "Node 加载测试时找不到需要的模块，没有运行任何测试",
			TestRanJudged: true,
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
		// 保存下来的输出整体就是一行 Node 的报错，可以确定来源：拒绝。
		err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: "Could not find 'src/a.test.ts'"}))
		if err == nil || !strings.Contains(err.Error(), "没有跑到测试") {
			t.Fatalf("旧记录整体只有一行 Could not find 时应拒绝, got %v", err)
		}
		// Could not find 后面还跟着别的内容：分不清是日志还是报错，放行。
		if err := CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: "Could not find 'config.json' in /r ✖ loads config ℹ tests 1"})); err != nil {
			t.Fatalf("旧记录的 Could not find 后面还有内容时应放行, got %v", err)
		}
		err = CheckRedFirst(dir, state(tasktypes.RedAttempt{Output: "Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/a.ts'"}))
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
		if why := taskpipeline.OldRedNeverReachedTest(truncatePreflightOutput(missingExport)); why == "" {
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

// 辅助进程的启动参数写成 -test.run=^redHelperTarget$。redHelperTarget 以小写开头，不是
// 测试函数，Go 不会把它当作测试运行；TestMain 看到这个参数就在开头按辅助进程处理并
// 退出，不会走到测试阶段。这里不需要留一个同名的空测试函数（空的 Test 函数会被报告
// 为「通过」，还会被算进覆盖率）。

// TestTaskStart_JudgesRedOnFullOutput 钉住 task start 的接线：「命令有没有跑到测试」
// 必须在截断前的完整输出上判定。红记录只保存前 300 字节，这条测试让命令先输出
// 400 个字符再输出特征，所以特征不会出现在已保存的输出里——如果接线改回对截断后的
// 输出做判断，NoTestRan 会是空的，测试变红。
func TestTaskStart_JudgesRedOnFullOutput(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "t@t.com")
	runGit(t, dir, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")
	// forge 只在声明了契约的仓库里记录任务状态。
	if _, stderr, code := runForge(t, dir, "change", "init"); code != 0 {
		t.Fatalf("forge change init exited %d: %s", code, stderr)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// forge 按空白切分命令、不经 shell，所以参数里不能有空格：用 ~ 代替，辅助进程
	// 输出时还原。输出的特征与 Node 的真实报错一致（Error 后有一个空格）。
	// 400 个字符会占满红记录的保存上限（300 字节），特征只出现在完整输出里。
	prefix := strings.Repeat("x", 400)
	tail := "Error~[ERR_MODULE_NOT_FOUND]:~Cannot~find~module~'/r/missing.ts'"
	redCmd := self + " -test.run=^redHelperTarget$ -- " + prefix + " " + tail

	// runForge 把标准输出和标准错误合并后作为第一个返回值返回。
	combined, _, code := runForge(t, dir, "task", "start", "--ref", "feat/judge-on-full-output",
		"--title", "judge red on full output", "--agent", "test",
		"--accept", "true ::", "--accept-red", redCmd)
	if code != 0 {
		t.Fatalf("task start exited %d: %s", code, combined)
	}

	state, err := taskpipeline.LoadTaskState(dir, "feat/judge-on-full-output")
	if err != nil {
		t.Fatalf("load task state: %v", err)
	}
	if len(state.RedAttempts) != 1 {
		t.Fatalf("want 1 red attempt, got %d", len(state.RedAttempts))
	}
	got := state.RedAttempts[0]
	if got.Exit != 1 {
		t.Fatalf("red command should exit 1, got %d (output %q)", got.Exit, got.Output)
	}
	if strings.Contains(got.Output, "ERR_MODULE_NOT_FOUND") {
		t.Fatalf("测试样例的前提不成立：已保存的输出不应含有特征, got %q", got.Output)
	}
	if got.NoTestRan == "" {
		t.Fatalf("特征出现在 300 字节之后：NoTestRan 必须按完整输出判定为非空 (run=%q exit=%d output=%q)", got.Run, got.Exit, got.Output)
	}
	if !strings.Contains(combined, "先失败证明无效") {
		t.Fatalf("登记无效红记录时应在终端提示, output: %q", combined)
	}
}

// TestRedNeverReachedTest_MixedRunIsNotRejected 钉住一次运行里既有断言失败又有加载
// 失败的情况：例如 node --test 同时跑两个文件，一个真的断言失败，另一个引用了不存在的
// 模块。这次运行确实有测试跑过并断言失败，记录有效，不能因为输出里同时出现了加载
// 失败的特征就整条拒绝（独立评审第二轮用实跑复现）。
//
// 样例取自 Node v24.22.1 的真实输出（路径已简化）。✖ failing tests: 这种汇总行在只有
// 加载失败时也会出现，不能作为「有断言失败」的依据；AssertionError 才是。
func TestRedNeverReachedTest_MixedRunIsNotRejected(t *testing.T) {
	mixed := "Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/missing.ts' imported from /r/src/bad.test.js\n" +
		"✖ src/bad.test.js (70.158ms)\n✖ new behaviour (0.8906ms)\nℹ tests 2\nℹ pass 0\nℹ fail 2\n" +
		"✖ failing tests:\ntest at src/ok.test.js:3:1\n✖ new behaviour (0.8906ms)\n" +
		"AssertionError [ERR_ASSERTION]: Expected values to be strictly equal:\n\n1 !== 2\n" +
		"code: 'ERR_ASSERTION', actual: 1, expected: 2, operator: 'strictEqual'\n"
	if why := redNeverReachedTestOnFullOutput(mixed); why != "" {
		t.Fatalf("有断言失败的运行不能被判为没有跑到测试, got %q", why)
	}
	// 旧记录只保存了前 300 字节：断言失败出现在输出靠后的位置，保存不下来。对旧记录
	// 无法确认这次运行是否有效，所以保持拒绝，由提示里的说明告诉用户怎么处理。
	if why := taskpipeline.OldRedNeverReachedTest(truncatePreflightOutput(mixed)); why == "" {
		t.Fatal("旧记录看不到后面的断言失败，应保持拒绝")
	}

	// 只有加载失败的汇总行不算断言失败：仍然拒绝。
	onlyLoad := "✖ src/bad.test.js (70.158ms)\n✖ failing tests:\ntest at src/bad.test.js:1:1\n" +
		"✖ src/bad.test.js (70.158ms)\n'test failed'\n"
	if why := redNeverReachedTestOnFullOutput("Error [ERR_MODULE_NOT_FOUND]: Cannot find module '/r/missing.ts'\n" + onlyLoad); why == "" {
		t.Fatal("只有加载失败的运行仍应被识别为没有跑到测试")
	}
}

// TestRedAttempts_EmptyOutputNeverReachedTest 钉住「命令失败了但什么都没有输出」这一类
// 红记录。样例取自 JustForMe 的真实记录——用 grep -q 证明「某个名字当时不在文件里」。
// 写代码之前这个条件天然成立，它没有断言任何行为，证明不了新行为先失败过。依据是
// 常见测试工具在断言失败时都会打印失败信息（见 taskpipeline.RedPrintedNothing 的说明）。
func TestRedAttempts_EmptyOutputNeverReachedTest(t *testing.T) {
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

	state := func(output string) *tasktypes.TaskState {
		run := "grep -q NewThing src/app.ts"
		return &tasktypes.TaskState{
			TaskRef:    "feat/x",
			Acceptance: []tasktypes.AcceptanceCriterion{{Run: run, Passed: true}},
			HeadCommit: head,
			RedAttempts: []tasktypes.RedAttempt{{
				Run: run, Exit: 1, Head: head, Output: output,
				At: time.Now().UTC().Format(time.RFC3339),
			}},
		}
	}

	for name, output := range map[string]string{"没有输出": "", "只有空白": "  \t "} {
		t.Run(name, func(t *testing.T) {
			err := CheckRedFirst(dir, state(output))
			if err == nil || !strings.Contains(err.Error(), "没有输出") {
				t.Fatalf("命令失败但没有任何输出的红记录必须被拒, got %v", err)
			}
		})
	}

	t.Run("有输出则不看这一条", func(t *testing.T) {
		if err := CheckRedFirst(dir, state("✖ new thing (1.2ms)\nℹ tests 1\nℹ fail 1")); err != nil {
			t.Fatalf("有输出的红记录不由这条规则处理, got %v", err)
		}
	})
}

// TestTaskOverride_RedFirst 钉住先失败证明的豁免：进行中的任务带着一条无效的红记录时，
// 可以用一个显式的、带理由的豁免完成，不必中止任务再重开。
//
// 场景与真实情况一致：红命令是 test -f，它没有输出，按规则不是有效的红记录。
//   - 不设豁免：task complete 被拒绝。
//   - 豁免不带理由：命令失败，之后 task complete 仍然被拒绝。
//   - 豁免带理由：task complete 通过。
func TestTaskOverride_RedFirst(t *testing.T) {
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

	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/stale-red", "--branch",
		"--accept", "true ::", "--accept-red", "test -f missing.txt"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "feat: work")
	for _, args := range [][]string{
		{"task", "gate", "task-implement"},
		{"task", "verify-acceptance"},
		{"review", "pass", "--ref", "feat/stale-red", "--reviewer", "rev-stale", "--score", "80", "--criteria-reviewed", "0"},
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}

	// 完成门禁与 task complete 同口径：不设豁免时，无效的红记录在门禁这一步就应当被拦住，
	// 不能等门禁通过、走到最后一条命令才发现（见 task_gate.go 中验收前置的同一约定）。
	out, _, code := runForge(t, dir, "task", "gate", "task-complete")
	if code == 0 {
		t.Fatalf("带着无效红记录时完成门禁应被拒，却通过了: %s", out)
	}
	if !strings.Contains(out, "先失败证明无效") {
		t.Fatalf("完成门禁的拒绝理由应是「先失败证明无效」: %s", out)
	}

	// 门禁只检查、不写审计记录：被拦住的时候反复运行它，不应留下任何豁免记录。
	if n := len(redFirstEscapeEntries(t, dir, "feat/stale-red")); n != 0 {
		t.Fatalf("未设豁免时不应有豁免的审计记录, got %d", n)
	}

	// 不设豁免时，交付单就应当把这条记录标出来，不必等到门禁或 task complete 才发现。
	report, _, _ := runForge(t, dir, "task", "report", "--ref", "feat/stale-red")
	if line := redFirstReportLine(t, report); !strings.Contains(line, "1 条没有跑到测试") || !strings.Contains(line, "按现行规则无效") {
		t.Fatalf("不设豁免时交付单应标出无效的红记录: %s", line)
	}

	// 豁免不带理由：命令失败，任务状态不变。
	out, _, code = runForge(t, dir, "task", "override", "--ref", "feat/stale-red", "--red-first", "disable")
	if code == 0 {
		t.Fatalf("不带理由的豁免应被拒绝，却通过了: %s", out)
	}
	if _, _, code := runForge(t, dir, "task", "gate", "task-complete"); code == 0 {
		t.Fatal("豁免没有生效：完成门禁不应通过")
	}

	// 豁免带理由：完成门禁通过。
	if out, _, code := runForge(t, dir, "task", "override", "--ref", "feat/stale-red",
		"--red-first", "disable", "--reason", "任务在规则收紧之前开工，红记录已无法重新登记"); code != 0 {
		t.Fatalf("带理由的豁免应成功: %s", out)
	}
	// 设置豁免后，交付单写明这条记录已豁免、不算有效的先失败证明，并带上理由。
	report, _, _ = runForge(t, dir, "task", "report", "--ref", "feat/stale-red")
	if line := redFirstReportLine(t, report); !strings.Contains(line, "已豁免") || !strings.Contains(line, "不算有效的先失败证明") || !strings.Contains(line, "任务在规则收紧之前开工") {
		t.Fatalf("设置豁免后交付单应写明已豁免及理由: %s", line)
	}
	// 门禁可以反复运行：设了豁免之后每次都通过，但同样不写审计记录。
	for i := 0; i < 3; i++ {
		if out, _, code := runForge(t, dir, "task", "gate", "task-complete"); code != 0 {
			t.Fatalf("设置豁免后完成门禁应通过: %s", out)
		}
	}
	if n := len(redFirstEscapeEntries(t, dir, "feat/stale-red")); n != 0 {
		t.Fatalf("反复运行门禁不应写豁免的审计记录, got %d", n)
	}
	if out, _, code := runForge(t, dir, "task", "complete"); code != 0 {
		t.Fatalf("设置豁免后 task complete 应通过: %s", out)
	}

	// 豁免是有代价的：使用后留一条审计记录，写明被豁免的命令和理由。门禁反复运行过，
	// 所以这条记录只能来自 task complete——恰好一条。
	escapes := redFirstEscapeEntries(t, dir, "feat/stale-red")
	if len(escapes) != 1 {
		t.Fatalf("应恰好有一条先失败证明豁免的审计记录, got %d", len(escapes))
	}
	if d := escapes[0].Detail; !strings.Contains(d, "test -f missing.txt") || !strings.Contains(d, "任务在规则收紧之前开工") {
		t.Fatalf("审计记录应写明被豁免的命令和理由, got %q", d)
	}
}

// redFirstEscapeEntries 返回任务留下的、关于先失败证明豁免的审计记录。
func redFirstEscapeEntries(t *testing.T, dir, ref string) []*checklog.Entry {
	t.Helper()
	entries, err := checklog.LoadForTask(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	var escapes []*checklog.Entry
	for i := range entries {
		if entries[i].Check == checklog.CheckEscapeHatch && checklog.EscapeGateOf(&entries[i]) == taskpipeline.EscapeGateRedFirst {
			escapes = append(escapes, &entries[i])
		}
	}
	return escapes
}

// redFirstReportLine 取出交付单里「先失败证明」那一行。
func redFirstReportLine(t *testing.T, report string) string {
	t.Helper()
	for _, l := range strings.Split(report, "\n") {
		if strings.Contains(l, "先失败证明") {
			return strings.TrimSpace(l)
		}
	}
	t.Fatalf("交付单缺少「先失败证明」一行:\n%s", report)
	return ""
}

// TestTaskOverride_RedFirstDoesNotCoverOtherRejections 钉住豁免的范围：它只放行
// 「红记录没有跑到测试」这一种拒绝。红记录没有转绿时，设置了豁免的任务仍然不能完成。
func TestTaskOverride_RedFirstDoesNotCoverOtherRejections(t *testing.T) {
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

	// 红命令是测试程序的辅助进程：它有输出、以 1 退出，是一条有效的红记录；验收判据
	// 是另一条命令，所以这条红记录永远不会转绿。
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/never-green", "--branch",
		"--accept", "true ::", "--accept-red", self+" -test.run=^redHelperTarget$ -- x assertion-failed"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "feat: work")
	for _, args := range [][]string{
		{"task", "gate", "task-implement"},
		{"task", "verify-acceptance"},
		{"task", "override", "--ref", "feat/never-green", "--red-first", "disable", "--reason", "任何理由都不应放行其他拒绝"},
		{"review", "pass", "--ref", "feat/never-green", "--reviewer", "rev-never", "--score", "80", "--criteria-reviewed", "0"},
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}
	// 设置了豁免，完成门禁仍然拒绝，理由是「没有转绿」而不是「没有跑到测试」：
	// 豁免放行的只是后者。
	out, _, code := runForge(t, dir, "task", "gate", "task-complete")
	if code == 0 {
		t.Fatalf("红记录没有转绿时，设置了豁免也不应通过完成门禁，却通过了: %s", out)
	}
	if !strings.Contains(out, "未闭合") {
		t.Fatalf("完成门禁的拒绝理由应是「未闭合」: %s", out)
	}
	if n := len(redFirstEscapeEntries(t, dir, "feat/never-green")); n != 0 {
		t.Fatalf("没有被豁免的记录，不应有豁免的审计记录, got %d", n)
	}
}

// TestTaskOverride_ExcusedRecordStillMustTurnGreen 钉住豁免放行的范围：它只跳过「红记录没有
// 跑到测试」这一项判断，后面的检查照常进行。
//
// 独立评审找到了一个漏洞（用真实流程复现）：一条红记录在开工时按完整输出判定为「跑到了
// 测试」，所以 NoTestRan 为空；但保存下来的输出只留前 300 字节，前部恰好有一句加载失败
// 的报错。完成时如果退回去看保存的输出，就会把它误判成「没有跑到测试」，再被豁免整条
// 放行——连「后来必须通过」也跳过了。同时运行多个测试文件时，这种输出是可能出现的。
func TestTaskOverride_ExcusedRecordStillMustTurnGreen(t *testing.T) {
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

	run := "go test ./... -run TestNew"
	// 完整输出：加载失败的报错在前部，真正的断言失败在后面（用 Node 的 AssertionError
	// 作断言失败的标记，完整输出的判定以它为依据）。开工时的判定看完整输出，因为
	// 有断言失败，所以判定为「跑到了测试」，NoTestRan 为空。
	full := "FAIL\tsome/pkg [setup failed]\n" + strings.Repeat("x", 400) + "\nAssertionError [ERR_ASSERTION]: expected values to be equal\n" + strings.Repeat("y", 80) + "\nFAIL\n"
	if why := redNeverReachedTestOnFullOutput(full); why != "" {
		t.Fatalf("测试样例的前提不成立：按完整输出应判定为跑到了测试, got %q", why)
	}
	// 保存下来的输出只有前 300 字节，看不到后面那句断言失败。
	saved := truncatePreflightOutput(full)
	if strings.Contains(saved, "AssertionError") {
		t.Fatalf("测试样例的前提不成立：保存的输出不应含有断言失败的标记")
	}
	record := tasktypes.RedAttempt{
		Run: run, Exit: 1, Head: head, Output: saved, NoTestRan: "",
		At: time.Now().UTC().Format(time.RFC3339),
	}
	state := func(r tasktypes.RedAttempt) *tasktypes.TaskState {
		return &tasktypes.TaskState{
			TaskRef:     "feat/x",
			HeadCommit:  head,
			RedAttempts: []tasktypes.RedAttempt{r},
			// 任务设置了带理由的豁免。
			Overrides: tasktypes.TaskOverrides{RedFirst: "disable", RedFirstReason: "任务在规则收紧之前开工"},
		}
	}

	// 新记录：登记时已经按完整输出判断过（TestRanJudged 为 true，NoTestRan 为空）。
	// 完成时不重新判断，所以这条记录不会被视为「没有跑到测试」，豁免对它不适用；
	// 它后来一直没有通过，必须以「未闭合」拒绝。
	fresh := record
	fresh.TestRanJudged = true
	if err := CheckRedFirst(dir, state(fresh)); err == nil || !strings.Contains(err.Error(), "未闭合") {
		t.Fatalf("新记录：跑到了测试但后来没有通过，豁免不适用，必须以「未闭合」拒绝, got %v", err)
	}
}

// TestTaskOverride_RealRecordThatRanTestIsNotExcused 与上一条测试相同，但红记录由真实的
// task start 登记，而不是手工构造：独立评审就是这样复现了漏洞。命令的输出分三段——
// 前部是加载失败的报错，中间是足够长的填充，最后是断言失败。登记时按完整输出判定为
// 「跑到了测试」；保存下来的输出只留前 300 字节，看不到最后那句断言失败。
// 这条记录后来一直没有通过，所以即使任务设置了带理由的豁免，任务也不能完成。
func TestTaskOverride_RealRecordThatRanTestIsNotExcused(t *testing.T) {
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

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// 参数里不能有空格：用 ~ 代替，辅助进程输出时还原。
	redCmd := self + " -test.run=^redHelperTarget$ -- " +
		"FAIL~pkg/x~[setup~failed] " + strings.Repeat("x", 400) + " AssertionError~[ERR_ASSERTION]:~values~differ"
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/ran-but-never-green", "--branch",
		"--accept", "true ::", "--accept-red", redCmd); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}

	// 登记下来的记录：按完整输出判定为「跑到了测试」，并且带着「登记时已判断」的标记。
	state, err := taskpipeline.LoadTaskState(dir, "feat/ran-but-never-green")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.RedAttempts) != 1 {
		t.Fatalf("want 1 red attempt, got %d", len(state.RedAttempts))
	}
	got := state.RedAttempts[0]
	if !got.TestRanJudged || got.NoTestRan != "" {
		t.Fatalf("这条记录应当在登记时被判定为跑到了测试, judged=%v no_test_ran=%q", got.TestRanJudged, got.NoTestRan)
	}
	if strings.Contains(got.Output, "AssertionError") {
		t.Fatalf("测试样例的前提不成立：保存的输出不应含有断言失败的标记, got %q", got.Output)
	}

	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "feat: work")
	for _, args := range [][]string{
		{"task", "gate", "task-implement"},
		{"task", "verify-acceptance"},
		{"task", "override", "--ref", "feat/ran-but-never-green", "--red-first", "disable", "--reason", "任何理由都不应放行这条记录"},
		{"review", "pass", "--ref", "feat/ran-but-never-green", "--reviewer", "rev-ran", "--score", "80", "--criteria-reviewed", "0"},
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}
	out, _, code := runForge(t, dir, "task", "gate", "task-complete")
	if code == 0 {
		t.Fatalf("红记录跑到了测试但后来没有通过，设置豁免后完成门禁也不应通过，却通过了: %s", out)
	}
	if !strings.Contains(out, "未闭合") {
		t.Fatalf("完成门禁的拒绝理由应是「未闭合」: %s", out)
	}
}

// TestTaskOverride_ExcusedRecordStillChecksHistory 钉住豁免放行的范围：被豁免的红记录仍然
// 要通过「红记录的提交在当前历史里」和「红记录绑定开工时刻」这两项检查。豁免只说明
// 「这条记录没有跑到测试可以接受」，不能说明「这条记录的来历可以不问」。
func TestTaskOverride_ExcusedRecordStillChecksHistory(t *testing.T) {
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

	// 一条没有跑到测试、任务已为它设置豁免的红记录。
	excused := tasktypes.RedAttempt{
		Run: "test -f missing.txt", Exit: 1, Head: head,
		Output: "Could not find 'missing.txt'", NoTestRan: "Node 找不到测试文件", TestRanJudged: true,
		At: time.Now().UTC().Format(time.RFC3339),
	}
	state := func(r tasktypes.RedAttempt) *tasktypes.TaskState {
		return &tasktypes.TaskState{
			TaskRef:     "feat/x",
			HeadCommit:  head,
			RedAttempts: []tasktypes.RedAttempt{r},
			Overrides:   tasktypes.TaskOverrides{RedFirst: "disable", RedFirstReason: "任务在规则收紧之前开工"},
		}
	}

	// 来历正常：放行。
	if err := CheckRedFirst(dir, state(excused)); err != nil {
		t.Fatalf("来历正常的被豁免记录应放行, got %v", err)
	}
	// 红记录绑定的工作提交与任务开工时的不一致：仍然拒绝。
	unbound := excused
	unbound.Head = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	if err := CheckRedFirst(dir, state(unbound)); err == nil || !strings.Contains(err.Error(), "未绑定开工时刻") {
		t.Fatalf("被豁免的记录仍须绑定开工时刻, got %v", err)
	}
	// 红记录的提交不在当前历史里：仍然拒绝。红记录绑定的提交与任务开工时的提交保持
	// 一致（都指向那个不在当前历史里的提交），这样先触发的才是「历史归属」这一项，
	// 而不是上面的「绑定开工时刻」。
	orphan := redFirstCommitOnOrphanBranch(t, dir)
	foreign := excused
	foreign.Head = orphan
	foreignState := state(foreign)
	foreignState.HeadCommit = orphan
	if err := CheckRedFirst(dir, foreignState); err == nil || !strings.Contains(err.Error(), "不在当前分支历史里") {
		t.Fatalf("被豁免的记录的提交仍须在当前历史里, got %v", err)
	}
}

// redFirstCommitOnOrphanBranch 在一个不属于当前历史的孤立分支上做一个提交，返回它的
// 提交号。做完后切回原来的分支。
func redFirstCommitOnOrphanBranch(t *testing.T, dir string) string {
	t.Helper()
	branch := strings.TrimSpace(gitOutput(t, dir, "branch", "--show-current"))
	if branch == "" {
		t.Fatal("cannot tell which branch is checked out")
	}
	runGit(t, dir, "checkout", "-q", "--orphan", "orphan-probe")
	if err := os.WriteFile(filepath.Join(dir, "orphan.txt"), []byte("orphan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "orphan")
	sha := redFirstHead(t, dir)
	runGit(t, dir, "checkout", "-q", branch)
	return sha
}

// gitOutput 返回在 dir 下执行一条 git 命令的标准输出。
func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// TestTaskCompleteGate_ChecksRedFirstDeclared 钉住完成门禁与 task complete 同口径的另一处：
// 改了源码却没有登记任何红判据的任务，`task complete` 会以「先失败证明未登记」拒绝，完成
// 门禁也应当在门禁这一步拒绝，不能让问题拖到最后一条命令。
// 这个任务带的是 Go 源码文件，属于「行为类改动」。
func TestTaskCompleteGate_ChecksRedFirstDeclared(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "init")

	// 没有登记 --accept-red，也没有用 --red-first-waived 说明理由。
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/no-red", "--branch",
		"--accept", "true ::"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}
	if err := os.WriteFile(filepath.Join(dir, "feature.go"), []byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-qm", "feat: work")
	for _, args := range [][]string{
		{"task", "gate", "task-implement"},
		{"task", "verify-acceptance"},
		{"review", "pass", "--ref", "feat/no-red", "--reviewer", "rev-no-red", "--score", "80", "--criteria-reviewed", "0"},
	} {
		if out, errs, code := runForge(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s %s", args, out, errs)
		}
	}
	out, _, code := runForge(t, dir, "task", "gate", "task-complete")
	if code == 0 {
		t.Fatalf("改了源码却没有登记红判据时完成门禁应被拒，却通过了: %s", out)
	}
	if !strings.Contains(out, "先失败证明未登记") {
		t.Fatalf("完成门禁的拒绝理由应是「先失败证明未登记」: %s", out)
	}
}

// --goal-contract 的命令行行为：理由必填、先校验再改状态、与 --red-first 互斥。
// 豁免本身的判定见 internal/taskpipeline 的 TestGoalContract_EscapeAndBlockedWording。
func TestTaskOverride_GoalContract(t *testing.T) {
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
	if out, errs, code := runForge(t, dir, "task", "start", "--ref", "feat/gc", "--branch",
		"--accept", "true ::", "--red-first-waived", "测试豁免的命令行行为，没有行为改动"); code != 0 {
		t.Fatalf("task start: %s %s", out, errs)
	}

	overrides := func() taskpipeline.TaskOverrides {
		t.Helper()
		state, err := taskpipeline.LoadTaskState(dir, "feat/gc")
		if err != nil {
			t.Fatal(err)
		}
		return state.Overrides
	}

	// 不带理由：拒绝，任务状态不变。
	out, _, code := runForge(t, dir, "task", "override", "--ref", "feat/gc", "--goal-contract", "disable")
	if code == 0 || !strings.Contains(out, "必须同时用 --reason") {
		t.Fatalf("不带理由应被拒绝并说明原因，code=%d out=%s", code, out)
	}
	if o := overrides(); o.GoalContract != "" {
		t.Fatalf("不带理由时不应改动任务状态，got %+v", o)
	}

	// 只接受 disable。
	if _, _, code := runForge(t, dir, "task", "override", "--ref", "feat/gc", "--goal-contract", "skip", "--reason", "x"); code == 0 {
		t.Fatal("--goal-contract skip 应被拒绝")
	}

	// 与 --red-first 同时设置：拒绝（两者共用 --reason）。
	if _, _, code := runForge(t, dir, "task", "override", "--ref", "feat/gc", "--goal-contract", "disable",
		"--red-first", "disable", "--reason", "x"); code == 0 {
		t.Fatal("--goal-contract 与 --red-first 同时设置应被拒绝")
	}

	// 带理由：设置成功，理由进入任务状态。
	out, errs, code := runForge(t, dir, "task", "override", "--ref", "feat/gc", "--goal-contract", "disable",
		"--reason", "目标在开工后经人确认修订")
	if code != 0 {
		t.Fatalf("带理由的豁免应设置成功: %s %s", out, errs)
	}
	o := overrides()
	if o.GoalContract != "disable" || o.GoalContractReason != "目标在开工后经人确认修订" {
		t.Fatalf("豁免与理由应写入任务状态，got %+v", o)
	}
	if !strings.Contains(out, "goal-contract=disable") {
		t.Fatalf("设置后的输出应列出该豁免，out=%s", out)
	}
}
