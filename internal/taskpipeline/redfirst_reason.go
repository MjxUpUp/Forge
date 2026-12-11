package taskpipeline

import (
	"regexp"
	"strings"

	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// 这个文件是「一条红记录为什么没有跑到测试」的判定，只有这一份。
//
// 用到它的有三处：完成时的检查（决定被豁免的记录能否放行）、任务完成时汇总的事实
// 清单（决定哪些记录不计入先失败证明的尝试数）、交付单。三处必须对同一条记录得出
// 相同的结论，所以它们都调用 RedNeverReachedReason，不各自判断。
//
// 此前事实清单用的是另一个更简单的条件（任务设了豁免且 NoTestRan 非空），对「登记时
// 还没有保存判定结论」的旧记录，它与完成时的检查不一致：任务被放行，完成记录却把那条
// 记录算作一次有效的先失败证明。

// ReasonNotFinished、ReasonNoOutput 是拒绝信息和开工提示共用的文字，说明命令为什么
// 没有跑到测试。完成时的检查和 task start 的提示都引用它们，两处因此说法一致。
const (
	ReasonNotFinished = "命令没有跑完（超时，或命令不存在、无法执行）"
	ReasonNoOutput    = "命令失败了，但没有输出任何内容。断言失败的测试都会打印失败信息，所以这条命令不是一条测试（例如用 grep -q 或 test -f 检查某个东西当时不存在：这只说明写代码之前它不在，没有断言任何行为）"
)

// redNeverStarted 报告一条红记录是否因为命令没有跑完而失败。task start 在命令超时、
// 命令不存在或没有执行权限时记退出码 -1。这些情况下没有任何测试结果，这条红记录
// 同样证明不了新行为先失败过。
func RedNeverStarted(r tasktypes.RedAttempt) bool {
	return r.Exit == -1
}

// redPrintedNothing 报告一条红记录是否「命令失败了，但没有输出任何内容」。
//
// 依据是一项观察：常见测试工具在断言失败时都会打印失败信息（实测过 go test 的普通
// 和 -json 两种输出，以及 node --test 的普通和精简报告；go test 不带 -v 时也有
// 131 字节）。所以一条失败了却什么都不输出的命令，多半不是测试，例如 grep -q 或
// test -f：它们只说明某个东西当时不存在，写代码之前这个条件天然成立。
//
// 这不是对所有测试工具的证明。某个工具如果支持在失败时保持静默（例如 --quiet 之类
// 的参数），它的红记录会被这条规则拒绝。遇到这种情况，去掉静默参数重新登记即可。
// 这条规则对新旧记录都适用：空输出不会被截断改写。它只说明「不像测试」，不能证明
// 一条有输出的命令跑的就是测试——那是整个检查一贯的取舍。
func RedPrintedNothing(r tasktypes.RedAttempt) bool {
	return r.Exit != 0 && r.Exit != -1 && strings.TrimSpace(r.Output) == ""
}

// oldJustCouldNotFind 匹配「整段输出只有一行 Could not find '…'」。保存过的旧记录里换行
// 已被换成空格，所以用整体匹配来判断后面是否还有别的内容。
var oldJustCouldNotFind = regexp.MustCompile(`^Could not find '[^']+'$`)

// OldRedNeverReachedTest 用于判定结论这个字段出现之前登记的红记录：只能看到截断到
// 300 字节、换行被换成空格之后的输出。在这里只认不依赖位置的特征。Could not find '…'
// 只在保存下来的输出整体就是这一行时才算：后面还跟着其他内容时，分不清它来自 Node
// 还是被测代码打印的日志；整段输出就这一行时可以确定是 Node 的报错，因为测试一旦
// 跑过，输出里还会有测试框架的行。
func OldRedNeverReachedTest(output string) string {
	if oldJustCouldNotFind.MatchString(strings.TrimSpace(output)) {
		return "Node 找不到测试文件，这条命令没有运行任何测试"
	}
	if strings.Contains(output, "Error [ERR_MODULE_NOT_FOUND]") || strings.Contains(output, "Cannot find module '") || strings.Contains(output, "Cannot find module \"") {
		return "Node 加载测试时找不到需要的模块，没有运行任何测试"
	}
	if strings.Contains(output, "does not provide an export named") {
		return "Node 加载测试时发现模块缺少测试要的导出，没有运行任何测试"
	}
	if strings.Contains(output, "[setup failed]") {
		return "go test 找不到要测试的包，或包里没有 Go 文件，没有运行任何测试"
	}
	return ""
}

// RedNeverReachedReason 报告一条红记录为什么「失败了，但没有跑到测试」；跑到了测试时
// 返回空串。
func RedNeverReachedReason(r tasktypes.RedAttempt) string {
	if r.TestRanJudged {
		// 登记时已经按完整输出判断过，结论就是 NoTestRan（空串即「跑到了测试」）。
		// 不在这里重新判断：能看到的只有截断后的输出，一条跑到了测试的记录可能因为
		// 前部恰好有加载失败的报错而被误判。
		return r.NoTestRan
	}
	// 走到这里的是判定结论这个字段出现之前登记的旧记录，只能退回看已保存的输出：
	// 那是截断到 300 字节、换行被换成空格之后的文本，特征可能已被截掉，所以对旧记录
	// 只拦确定无疑的形态（见 OldRedNeverReachedTest）。
	why := OldRedNeverReachedTest(r.Output)
	if why == "" && RedNeverStarted(r) {
		why = ReasonNotFinished
	}
	if why == "" && RedPrintedNothing(r) {
		why = ReasonNoOutput
	}
	return why
}

// IsExcusedRedAttempt 报告一条红记录在这个任务里是否属于「被豁免的」：任务设置了先失败
// 证明的豁免，且这条记录没有跑到测试。完成时的检查据此放行，事实清单据此不把它计入
// 先失败证明的尝试数。
func IsExcusedRedAttempt(o tasktypes.TaskOverrides, r tasktypes.RedAttempt) bool {
	return RedFirstOverridden(o) && strings.TrimSpace(r.Run) != "" && r.Exit != 0 && RedNeverReachedReason(r) != ""
}
