package clitask

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// 预跑的用途是「把基线摆出来：先知道哪条判据现在是红的」。所以它必须按判据本来的意思判定：
// 退出码为 0，并且输出里有期望的子串。只看退出码的话，一条测试还没写的判据会显示成通过。
//
// TestRunAcceptancePreflight_ExpectedIsChecked 是这个任务的先失败判据，刻意不拆子用例：
// 登记的判据靠输出里的「--- PASS: <本函数名> (」判定，子用例的名字以它为前缀。
func TestRunAcceptancePreflight_ExpectedIsChecked(t *testing.T) {
	// 命令退出码为 0、输出固定。期望子串不在输出里——判据应当算不通过。
	pre := RunAcceptancePreflight(t.TempDir(), []tasktypes.AcceptanceCriterion{
		{Run: "go version", Expected: "THIS-NOT-IN-OUTPUT"},
	})
	if pre.Passed != 0 || pre.Total != 1 {
		t.Fatalf("退出码 0 但输出里没有期望子串的判据不应算通过，得到 %d/%d", pre.Passed, pre.Total)
	}
	if len(pre.Fails) != 1 {
		t.Fatalf("应有一条不通过的记录，得到 %+v", pre.Fails)
	}
	if !strings.Contains(pre.Fails[0].Reason, "期望输出") {
		t.Errorf("不通过的原因应写明是输出里没有期望输出，得到 %q", pre.Fails[0].Reason)
	}

	// 期望子串在输出里：通过。
	pre = RunAcceptancePreflight(t.TempDir(), []tasktypes.AcceptanceCriterion{
		{Run: "go version", Expected: "go version"},
	})
	if pre.Passed != 1 {
		t.Errorf("退出码 0 且输出含期望子串的判据应通过，得到 %d/%d（%+v）", pre.Passed, pre.Total, pre.Fails)
	}
}

// 测试还不存在时 go test 退出码是 0。预跑要认出这种空跑，不能把它算作通过。
// 必须在仓库里执行：放在空目录里 go 会因为找不到模块而退出码 1，那样测试会因为
// 「命令失败」通过，根本没有走到识别空跑的那一支。
func TestRunAcceptancePreflight_SelectorMatchingNothingIsNotPass(t *testing.T) {
	pre := RunAcceptancePreflight(filepath.Join("..", ".."), []tasktypes.AcceptanceCriterion{
		{Run: "go test -v -count=1 ./internal/clitask/ -run TestZZDoesNotExistAnywhere"},
	})
	if len(pre.Fails) != 1 || pre.Fails[0].Exit != 0 {
		t.Fatalf("空跑的判据应记为不通过，且命令本身的退出码是 0（否则测的不是空跑），得到 %+v", pre.Fails)
	}
	if !strings.Contains(pre.Fails[0].Reason, "没有运行任何测试") {
		t.Errorf("不通过的原因应写明没有运行任何测试，得到 %q", pre.Fails[0].Reason)
	}
}

// 命令不存在：原因写明是命令没有正常结束，而不是超时。
func TestRunAcceptancePreflight_NotFinishedHasItsOwnReason(t *testing.T) {
	pre := RunAcceptancePreflight(t.TempDir(), []tasktypes.AcceptanceCriterion{
		{Run: "forge-no-such-command-xyz"},
	})
	if len(pre.Fails) != 1 {
		t.Fatalf("不存在的命令应有一条不通过的记录，得到 %+v", pre.Fails)
	}
	reason := pre.Fails[0].Reason
	if !strings.Contains(reason, "命令没有正常结束") {
		t.Errorf("命令不存在的原因应写明命令没有正常结束，得到 %q", reason)
	}
	if strings.Contains(reason, "超时") {
		t.Errorf("命令不存在不是超时，原因里不应提超时：%q", reason)
	}
}

// 真实命令上的一次端到端核对：空跑且带期望输出时，原因说的是「没有运行任何测试」。
// 判定顺序本身在 TestPreflightReason_Order 里逐项测，这里确认真实的 go test 输出
// 确实走进那一支。
func TestRunAcceptancePreflight_EmptyRunOutranksMissingExpected(t *testing.T) {
	pre := RunAcceptancePreflight(filepath.Join("..", ".."), []tasktypes.AcceptanceCriterion{
		{Run: "go test -v -count=1 ./internal/clitask/ -run TestZZDoesNotExistAnywhere", Expected: "--- PASS: TestZZDoesNotExistAnywhere ("},
	})
	if len(pre.Fails) != 1 {
		t.Fatalf("空跑且缺期望输出的判据应有不通过记录，得到 %+v", pre.Fails)
	}
	if !strings.Contains(pre.Fails[0].Reason, "没有运行任何测试") {
		t.Errorf("原因应先说没有运行任何测试，得到 %q", pre.Fails[0].Reason)
	}
}

// 真实超时路径：命令一直不结束，到了预跑上限被中止——RunAcceptancePreflight 记为
// 不通过、退出码 -1、原因写明预跑超时及上限（不是「命令没有正常结束」或「退出码非 0」）。
// 把上限临时调低，用一条真正会等待的命令（Windows 用 ping，其它平台用 sleep）实跑，
// 不依赖 15 秒的真实等待。
func TestRunAcceptancePreflight_RealTimeout(t *testing.T) {
	old := preflightTimeout
	preflightTimeout = 1 * time.Second
	t.Cleanup(func() { preflightTimeout = old })

	wait := "sleep 5"
	if runtime.GOOS == "windows" {
		wait = "ping -n 5 127.0.0.1"
	}
	start := time.Now()
	pre := RunAcceptancePreflight(t.TempDir(), []tasktypes.AcceptanceCriterion{{Run: wait, Expected: "never"}})
	if len(pre.Fails) != 1 || pre.Total != 1 || pre.Passed != 0 {
		t.Fatalf("超时命令应有一条不通过记录，得到 %+v", pre)
	}
	f := pre.Fails[0]
	if f.Exit != -1 {
		t.Errorf("超时记录的退出码应为 -1，得到 %d", f.Exit)
	}
	for _, want := range []string{"预跑超时", "1 秒", "verify-acceptance 实跑时不受此限"} {
		if !strings.Contains(f.Reason, want) {
			t.Errorf("超时原因应包含 %q，得到 %q", want, f.Reason)
		}
	}
	if strings.Contains(f.Reason, "命令没有正常结束") {
		t.Errorf("超时不是「命令没有正常结束」，原因不应那样说：%q", f.Reason)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("命令应在上限附近被中止，实际耗时 %v", elapsed)
	}
}

// 超时要说清两件事：上限是多少、验收实跑不受这个限制。使用者分不清「预跑上限太短」
// 和「命令挂住了」的时候，会把一条其实没问题的判据当成有问题。
// 直接测原因的拼装（preflightReason），不依赖真实命令的耗时。
func TestPreflightReason_TimeoutSaysItsLimit(t *testing.T) {
	reason := preflightReason("go test ./...", "", -1, "", true)
	for _, want := range []string{"预跑超时", "15 秒", "verify-acceptance 实跑时不受此限"} {
		if !strings.Contains(reason, want) {
			t.Errorf("超时的原因应包含 %q，得到 %q", want, reason)
		}
	}
	// 超时优先于其它原因：即使输出里也没有期望输出，说的也该是超时。
	if got := preflightReason("go test ./...", "--- PASS: X (", -1, "partial", true); !strings.Contains(got, "预跑超时") {
		t.Errorf("超时应优先于其它原因，得到 %q", got)
	}
}

// 原因的五种形态与它们的先后顺序。空跑识别排在期望输出之前：测试还没写时，最准确的
// 原因是「没有运行任何测试」；说成「输出里没有期望输出」会让人以为测试跑了、只是结果不对。
func TestPreflightReason_Order(t *testing.T) {
	const emptyRun = "go test -v -count=1 ./internal/clitask/ -run TestZZNone"
	const emptyOut = "testing: warning: no tests to run\nPASS\nok  \tgithub.com/MjxUpUp/Forge/internal/clitask\t0.7s [no tests to run]\n"
	for _, tc := range []struct {
		name          string
		run, expected string
		code          int
		out           string
		timedOut      bool
		want          string
		notWant       string
	}{
		{"通过", "go version", "go version", 0, "go version go1.26", false, "", ""},
		{"没有期望输出时只看退出码", "go version", "", 0, "go version go1.26", false, "", ""},
		{"退出码非 0", "go version", "", 3, "boom", false, "退出码 3", "没有正常结束"},
		{"命令不存在", "forge-no-such-cmd", "", -1, "not found", false, "命令没有正常结束", "超时"},
		{"空跑排在期望输出之前", emptyRun, "--- PASS: TestZZNone (", 0, emptyOut, false, "没有运行任何测试", "没有期望输出"},
		{"输出里没有期望输出", "go version", "THIS", 0, "go version go1.26", false, "输出里没有期望输出：THIS", "没有运行任何测试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := preflightReason(tc.run, tc.expected, tc.code, tc.out, tc.timedOut)
			if tc.want == "" {
				if got != "" {
					t.Errorf("应通过（原因为空），得到 %q", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("原因应包含 %q，得到 %q", tc.want, got)
			}
			if tc.notWant != "" && strings.Contains(got, tc.notWant) {
				t.Errorf("原因不应包含 %q，得到 %q", tc.notWant, got)
			}
		})
	}
}

// task start 的输出要把原因说出来，而不是只有一个退出码。样例用的是生产代码会生成的文字。
func TestTaskStartPrintsPreflightReason(t *testing.T) {
	b := &strings.Builder{}
	printPreflightBaseline(b, &AcceptancePreflight{Total: 2, Passed: 0, Fails: []PreflightFail{
		{Command: "go test ./...", Exit: -1, Reason: preflightReason("go test ./...", "", -1, "", true)},
		{Command: "go version", Exit: 0, Reason: preflightReason("go version", "THIS", 0, "go version", false)},
	}})
	out := b.String()
	for _, want := range []string{"0/2 通过", "预跑超时", "15 秒", "输出里没有期望输出：THIS"} {
		if !strings.Contains(out, want) {
			t.Errorf("预跑输出应包含 %q，得到：\n%s", want, out)
		}
	}
}
