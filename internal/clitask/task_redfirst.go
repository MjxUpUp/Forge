package clitask

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// CheckRedFirst 核对「先红后绿」：每条 --accept-red 命令必须在开工时确实失败，
// 且同一 Run 的 --accept 判据现在通过。
//
// 这是机制能证明「测试先行」的唯一形态：它不猜 git 提交顺序、不看提交信息，只看
// 开工时实跑留下的退出码，以及此刻的绿判据。按 as 空（老任务）时零行为变化。
//
// 任务设置了先失败证明的豁免时，被豁免的红记录在这里放行并写一条审计记录。因此
// 这个函数有副作用，只由 `forge task complete` 调用；只查看、不记录的场合（完成门禁）
// 用 CheckRedFirstReadOnly。
//
// CheckRedFirst verifies the red-before-green fact: every --accept-red command must
// have failed at task start, and the green criterion with the same Run must pass now.
func CheckRedFirst(root string, s *tasktypes.TaskState) error {
	for _, r := range excusedRedAttempts(s) {
		row := checklog.EscapeHatchEntry(taskpipeline.EscapeGateRedFirst, checklog.EscapeReasonOverride, s.TaskRef,
			"先失败证明已豁免："+redNeverReachedReason(r)+"；理由："+s.Overrides.RedFirstReason+"；命令："+strings.TrimSpace(r.Run))
		row.TaskRef = s.TaskRef
		if err := checklog.Record(root, row); err != nil {
			return fmt.Errorf("先失败证明已豁免，但审计记录写入失败：%w", err)
		}
	}
	return checkRedFirst(root, s)
}

// CheckRedFirstReadOnly 与 CheckRedFirst 的判定完全相同，但不写审计记录。完成门禁用它：
// 门禁可能被反复运行，每次都留一条审计记录会让记录失去意义。
func CheckRedFirstReadOnly(root string, s *tasktypes.TaskState) error {
	return checkRedFirst(root, s)
}

// excusedRedAttempts 返回任务里被豁免的红记录：任务设置了豁免，且这条记录没有跑到
// 测试。任务没有设置豁免时返回空。
func excusedRedAttempts(s *tasktypes.TaskState) []tasktypes.RedAttempt {
	if s == nil || !taskpipeline.RedFirstOverridden(s.Overrides) {
		return nil
	}
	var out []tasktypes.RedAttempt
	for _, r := range s.RedAttempts {
		if strings.TrimSpace(r.Run) != "" && r.Exit != 0 && redNeverReachedReason(r) != "" {
			out = append(out, r)
		}
	}
	return out
}

func checkRedFirst(root string, s *tasktypes.TaskState) error {
	if s == nil || len(s.RedAttempts) == 0 {
		return nil
	}
	head := taskpipeline.GetHeadCommit(root)
	for _, r := range s.RedAttempts {
		run := strings.TrimSpace(r.Run)
		if run == "" {
			continue
		}
		// excused 记录当前这条红记录是否被豁免。每条记录重新判断。
		excused := false
		if r.Exit == 0 {
			if s.AllowGreen {
				continue
			}
			return fmt.Errorf("先失败证明缺失：%q 在开工时就已经通过（exit 0）——它证明不了新行为先失败过。换一条针对新行为的判据，或下一次用 --allow-green 显式留痕", run)
		}
		if strings.TrimSpace(r.Head) != strings.TrimSpace(s.HeadCommit) {
			return fmt.Errorf("先失败证明未绑定开工时刻：红快照 head=%s，任务开工 head=%s——红快照必须由 task start 当场拍下（事后 checkout 回基线补拍的记录不算）", shortSHA(r.Head), shortSHA(s.HeadCommit))
		}
		if why := redNeverReachedReason(r); why != "" {
			if !taskpipeline.RedFirstOverridden(s.Overrides) {
				return fmt.Errorf("先失败证明无效：%q 开工时失败了，但没有跑到测试——%s。%s", run, why, redRecordRecovery)
			}
			// 任务设置了先失败证明的豁免：这条记录「没有跑到测试」可以接受。豁免的只有
			// 这一件事——下面关于提交时间和历史归属的检查照常进行，被豁免的记录同样要有
			// 可信的来历。只有最后一项「后来必须通过」对它不适用：这条命令本来就不是测试，
			// 要求它转绿没有意义。审计记录由 CheckRedFirst 在调用这里之前写，这里不写：
			// 门禁会反复运行，不能每次都留记录。
			excused = true
		}
		if older, err := commitsOlderThan(root, s.HeadCommit, s.StartedAt); err == nil && older != "" {
			return fmt.Errorf("先失败证明可疑：%s 的提交早于任务开工时间（红快照是事后补拍的）——请在开工前登记红判据，或对回归修复用 --allow-green", older)
		}
		if r.Head != "" && head != "" && !isGitAncestor(root, r.Head, head) {
			return fmt.Errorf("先失败证明缺失：%q 的红记录来自 %s，它不在当前分支历史里——红证据必须来自本任务开工时的同一历史", run, shortSHA(r.Head))
		}
		if !excused && !hasPassingGreen(s, run) {
			return fmt.Errorf("先失败证明未闭合：%q 开工时确实失败过，但同一 run 的绿判据现在没有通过记录（go test 判据会按 -v 归一化后比较）。确认红判据与绿判据是同一条命令，且绿判据已在 verify-acceptance 里通过", run)
		}
	}
	return nil
}

// redNeverReachedTestOnFullOutput 报告一条红记录为何属于「命令失败了，但没有跑到测试」；
// 不属于时返回空串。output 必须是命令的完整输出，不能是截断或改写过换行的版本。
//
// 退出码非零只说明命令失败了。命令在加载阶段就失败、没有执行任何测试时，这条红记录
// 证明不了新行为先失败过。这里只认有明确特征的输出：
//   - Node：Could not find '…'（测试文件不存在）、ERR_MODULE_NOT_FOUND / Cannot find
//     module（模块不存在）、SyntaxError … does not provide an export named …（测试
//     要的导出还不存在）；
//   - Go：[setup failed]（包路径不存在，或包里没有 Go 文件）。
//
// 识别不出的输出一律放行——别的工具也有非零退出码，猜错会把合法的红记录拦掉。
//
// 有意不拦的：Go 的 [build failed]。测试引用了尚未实现的符号时会出现它，但它和普通的
// 编译错误是同一段输出，分不清。Node 的缺少导出写明了是哪个模块缺哪个导出，没有这种
// 歧义，所以拦。其余不拦的还有 pytest、jest 等本机没有实测过的测试工具的输出。测试
// 文件还不存在时 go test 的退出码是 0，那种情况由「开工时就已经通过」那条检查处理。
func redNeverReachedTestOnFullOutput(output string) string {
	// Node 的 --test 找不到测试文件时，整段输出只有一行 Could not find '…'（这是最
	// 常见的形态：测试还没写就登记了红判据）。要求整段输出就这一行：测试一旦跑了，
	// 输出里会有 Node 测试框架的统计行，哪怕被测代码在断言前打印了同一句话。
	if o := strings.TrimSpace(output); strings.HasPrefix(o, "Could not find '") && !strings.Contains(o, "\n") {
		return "Node 找不到测试文件，这条命令没有运行任何测试"
	}
	// 一次运行里既有加载失败又有断言失败（例如 node --test 跑两个文件，一个引用了不存在
	// 的模块，另一个真的断言失败）：有测试跑过并断言失败，这次运行是有效的。AssertionError
	// 只在测试执行并断言失败时出现；✖ failing tests: 这种汇总行在只有加载失败时也有，
	// 不能当作依据。
	if strings.Contains(output, "AssertionError") {
		return ""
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

// reasonNotFinished、reasonNoOutput 和 redRecordRecovery 是拒绝信息和开工提示共用的
// 文字：前两者说明命令为什么没有跑到测试，后者说明怎么恢复。两处必须说法一致。
const (
	reasonNotFinished = "命令没有跑完（超时，或命令不存在、无法执行）"
	reasonNoOutput    = "命令失败了，但没有输出任何内容。断言失败的测试都会打印失败信息，所以这条命令不是一条测试（例如用 grep -q 或 test -f 检查某个东西当时不存在：这只说明写代码之前它不在，没有断言任何行为）"
	redRecordRecovery = "先把测试写出来并确认它因为断言失败而变红，再登记 --accept-red。" +
		"红记录只在 task start 时登记；对已经开工的任务，用 forge task abort 清掉本任务的状态（不动代码）后重新 task start。" +
		"一次运行里同时有加载失败和断言失败时，可以把命令缩小到只跑那个断言失败的测试文件。"
)

// redNeverStarted 报告一条红记录是否因为命令没有跑完而失败。runPreflightCommand 在
// 命令超时、命令不存在或没有执行权限时记退出码 -1（见 task_preflight.go）。这些情况下
// 没有任何测试结果，这条红记录同样证明不了新行为先失败过。
func redNeverStarted(r tasktypes.RedAttempt) bool {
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
func redPrintedNothing(r tasktypes.RedAttempt) bool {
	return r.Exit != 0 && r.Exit != -1 && strings.TrimSpace(r.Output) == ""
}

// oldJustCouldNotFind 匹配「整段输出只有一行 Could not find '…'」。保存过的旧记录里换行
// 已被换成空格，所以用整体匹配来判断后面是否还有别的内容。
var oldJustCouldNotFind = regexp.MustCompile(`^Could not find '[^']+'$`)

// oldRedNeverReachedTest 用于本字段出现之前登记的红记录：只能看到截断到 300 字节、
// 换行被换成空格之后的输出。在这里只认不依赖位置的特征。Could not find '…' 只在
// 保存下来的输出整体就是这一行时才算：后面还跟着其他内容时，分不清它来自 Node 还是
// 被测代码打印的日志；整段输出就这一行时可以确定是 Node 的报错，因为测试一旦跑过，
// 输出里还会有测试框架的行。
func oldRedNeverReachedTest(output string) string {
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

// redNeverReachedReason 报告一条红记录为什么「失败了，但没有跑到测试」；跑到了测试
// 时返回空串。完成时的检查（CheckRedFirst）和交付单（task report）都用这一个函数，
// 两处对同一条记录的判断因此不会不一致。
func redNeverReachedReason(r tasktypes.RedAttempt) string {
	if r.TestRanJudged {
		// 登记时已经按完整输出判断过，结论就是 NoTestRan（空串即「跑到了测试」）。
		// 不在这里重新判断：能看到的只有截断后的输出，一条跑到了测试的记录可能因为
		// 前部恰好有加载失败的报错而被误判。
		return r.NoTestRan
	}
	// 走到这里的是 TestRanJudged 出现之前登记的旧记录，只能退回看已保存的输出：
	// 那是截断到 300 字节、换行被换成空格之后的文本，特征可能已被截掉，所以对旧记录
	// 只拦确定无疑的形态（见 oldRedNeverReachedTest）。
	why := oldRedNeverReachedTest(r.Output)
	if why == "" && redNeverStarted(r) {
		why = reasonNotFinished
	}
	if why == "" && redPrintedNothing(r) {
		why = reasonNoOutput
	}
	return why
}

// hasPassingGreen 找同一 Run 且已通过的绿判据。两侧都过 NormalizeGoTestRun：
// task start 会把带 expected 的 `go test …` 改写成 `go test -v …`，而 --accept-red
// 原样记录——整串比较会让合法流程永不匹配（review-rfe-1 P1-c 实证）。
func hasPassingGreen(s *tasktypes.TaskState, run string) bool {
	want := taskpipeline.NormalizeGoTestRun(run)
	for _, c := range s.Acceptance {
		if taskpipeline.NormalizeGoTestRun(c.Run) == want && c.Passed {
			return true
		}
	}
	return false
}

// isGitAncestor 报告 ancestor 是否是 head 的祖先（含相等）。
func isGitAncestor(root, ancestor, head string) bool {
	c := exec.Command("git", "merge-base", "--is-ancestor", ancestor, head)
	c.Dir = root
	return c.Run() == nil
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// requireCriteriaForChange 是 F1 的机械保证：带 --change 的任务在开工时就必须
// 有至少一条验收判据（change 三份产物已经把「怎样算解决」写死在实现之前，
// 这里把同一件事落到 task 考卷上）。--allow-empty-criteria 是留痕例外。
func requireCriteriaForChange(changeID string, criteria []tasktypes.AcceptanceCriterion, allowEmpty bool, s *tasktypes.TaskState) error {
	if changeID == "" || len(criteria) > 0 {
		return nil
	}
	if allowEmpty {
		s.AllowEmptyCriteria = true
		return nil
	}
	return fmt.Errorf("task start 拒绝：带 --change 启动的任务必须至少登记一条验收判据（`--accept \"run :: expected\"`）——判据要写在实现之前，否则「先有判据」无法证明。确实没有可执行判据时用 --allow-empty-criteria 显式留痕")
}

// commitsOlderThan 返回 startHead..HEAD 里 committer 时间早于 startedAt 的提交
// （短 sha，顿号分隔）。红快照必须诚实：如果实现早就提交过（先实现、再 checkout
// 回基线 start 的补拍场景），这些提交的时间戳会早于 StartedAt，git 本身能证伪。
func commitsOlderThan(root, startHead string, startedAt time.Time) (string, error) {
	if startedAt.IsZero() || strings.TrimSpace(startHead) == "" {
		return "", nil
	}
	start := startedAt
	// --first-parent：只看主线提交。合并一条开工前就存在的分支是常规操作，
	// 把它的第二父历史也算进来会误判成「事后补拍」（review-rfe-1 P2-b）。
	out, err := exec.Command("git", "-C", root, "log", "--first-parent", "--format=%h %ct", startHead+"..HEAD").Output()
	if err != nil {
		return "", err
	}
	var old []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		var ts int64
		if _, err := fmt.Sscanf(parts[1], "%d", &ts); err != nil {
			continue
		}
		// 容差 5 秒：秒级时间戳下无法区分同秒提交；2 分钟会让「先实现、回基线
		// 补拍、再快进合并」在 1 秒内通过的攻击（review-rfe-1 P2-a 实测 Score 87）。
		if ts < start.Add(-5*time.Second).Unix() {
			old = append(old, parts[0])
		}
	}
	return strings.Join(old, "、"), nil
}
