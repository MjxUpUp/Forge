package clitask

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// AcceptancePreflight 是 task start 时对验收判据的预跑结果。
// 失败不阻断 start：它的价值是让"判据写错"当场可见，而不是等任务做完。
type AcceptancePreflight struct {
	Total  int             `json:"total"`
	Passed int             `json:"passed"`
	Fails  []PreflightFail `json:"fails,omitempty"`
}

type PreflightFail struct {
	Command string `json:"command"`
	Exit    int    `json:"exit"`
	Output  string `json:"output"` // 截断到 300 字节
	Reason  string `json:"reason,omitempty"`
}

const (
	// preflightTimeout 是单条判据的预跑上限。预跑只服务于「判据当场可见」，
	// 不能把 task start 挂到验收套件（go test ./... 等）跑完为止。
	preflightTimeout = 15 * time.Second
	// preflightOutputLimit 是失败输出在摘要里保留的字节数——够看清第一处报错，
	// 又不至于把 start 输出刷屏。
	preflightOutputLimit = 300
)

// RunAcceptancePreflight 逐条执行 state.Acceptance 的 Run 字段，按判据本来的意思判定：
// 退出码为 0，并且输出里有期望的子串（与 verify-acceptance 的判定一致）。
// 每条最多 15s；命令按 strings.Fields 切分后直接 exec（与 verify-acceptance 同语义，不经 shell）。
// 不返回 error：预跑从不阻止 start；不通过的判据连同原因计入 Fails。
func RunAcceptancePreflight(root string, crits []tasktypes.AcceptanceCriterion) AcceptancePreflight {
	pre := AcceptancePreflight{}
	for _, c := range crits {
		run := strings.TrimSpace(c.Run)
		if run == "" {
			// file-* 断言等无 Run 的条目没有可执行命令——不计入 Total，
			// 否则「N/M 通过」会因为不存在的命令永远凑不满。
			continue
		}
		pre.Total++
		code, out := runPreflightCommand(root, run)
		reason := ""
		switch {
		case code == -1:
			reason = "命令没有执行完（超时，或命令不存在、无法执行）：" + truncatePreflightOutput(out)
		case code != 0:
			reason = fmt.Sprintf("退出码 %d", code)
		case c.Expected != "" && !strings.Contains(out, c.Expected):
			reason = "输出里没有期望输出：" + c.Expected
		case taskpipeline.RunSelectorMatchedNothing(run, out):
			reason = "测试命令没有运行任何测试（选择器没有匹配到测试）"
		}
		if reason == "" {
			pre.Passed++
			continue
		}
		pre.Fails = append(pre.Fails, PreflightFail{
			Command: run,
			Exit:    code,
			Output:  truncatePreflightOutput(out),
			Reason:  reason,
		})
	}
	return pre
}

// printPreflightBaseline 把预跑的基线打印出来。每条不通过的判据都带上原因——
// 只给一个退出码的话，「命令没有执行完」和「判据不通过」分不清。
func printPreflightBaseline(w io.Writer, pre *AcceptancePreflight) {
	fmt.Fprintf(w, "验收预跑：%d/%d 通过（失败不阻断，只记录基线）\n", pre.Passed, pre.Total)
	for i, f := range pre.Fails {
		if i >= 3 {
			fmt.Fprintf(w, "  …还有 %d 条不通过\n", len(pre.Fails)-3)
			break
		}
		fmt.Fprintf(w, "  ✗ %s（%s）\n", f.Command, f.Reason)
	}
}

// runPreflightCommand 在 root 下执行一条判据，返回退出码与合并输出。
// 切分/执行语义与 taskpipeline.RunTestCommandCode 一致：strings.Fields + 直接
// exec（不经 shell），因此引号、管道、&& 都不生效；spawn 失败与超时记 -1。
func runPreflightCommand(root, run string) (int, string) {
	parts := strings.Fields(run)
	if len(parts) == 0 {
		return -1, "empty command"
	}
	ctx, cancel := context.WithTimeout(context.Background(), preflightTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, parts[0], parts[1:]...)
	c.Dir = root
	c.Env = os.Environ()
	out, err := c.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return -1, "超时"
	}
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	}
	// spawn 失败（命令不存在、无执行权限等）时 CombinedOutput 通常为空；
	// 回填 err 让「判据写错」当场可读，而不是只留一个 exit -1。
	if len(out) == 0 {
		return -1, err.Error()
	}
	return -1, string(out)
}

// truncatePreflightOutput 把预跑输出压成单行摘要：按字节截断到 300（不切断
// UTF-8 rune），再把换行替换成空格。只在失败条目上调用。
func truncatePreflightOutput(out string) string {
	if len(out) > preflightOutputLimit {
		out = out[:preflightOutputLimit]
		for len(out) > 0 && !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	out = strings.ReplaceAll(out, "\r\n", " ")
	out = strings.ReplaceAll(out, "\n", " ")
	out = strings.ReplaceAll(out, "\r", " ")
	return strings.TrimSpace(out)
}
