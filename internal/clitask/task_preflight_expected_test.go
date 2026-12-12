package clitask

import (
	"path/filepath"
	"strings"
	"testing"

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

// 超时、命令不存在这类「命令没有跑完」要与「判据不通过」分开：预跑的输出靠 Exit 显示原因。
func TestRunAcceptancePreflight_NotFinishedHasItsOwnReason(t *testing.T) {
	pre := RunAcceptancePreflight(t.TempDir(), []tasktypes.AcceptanceCriterion{
		{Run: "forge-no-such-command-xyz"},
	})
	if len(pre.Fails) != 1 {
		t.Fatalf("不存在的命令应有一条不通过的记录，得到 %+v", pre.Fails)
	}
	if !strings.Contains(pre.Fails[0].Reason, "没有执行完") {
		t.Errorf("命令不存在的原因应写明命令没有执行完，得到 %q", pre.Fails[0].Reason)
	}
}

// task start 的输出要把原因说出来，而不是只有一个退出码。
func TestTaskStartPrintsPreflightReason(t *testing.T) {
	b := &strings.Builder{}
	printPreflightBaseline(b, &AcceptancePreflight{Total: 2, Passed: 0, Fails: []PreflightFail{{Command: "go test ./...", Exit: -1, Reason: "命令没有执行完：超时（上限 15s）"},
		{Command: "go version", Exit: 0, Reason: "输出里没有期望输出：THIS"},
	}})
	out := b.String()
	for _, want := range []string{"0/2 通过", "命令没有执行完：超时", "输出里没有期望输出：THIS"} {
		if !strings.Contains(out, want) {
			t.Errorf("预跑输出应包含 %q，得到：\n%s", want, out)
		}
	}
}
