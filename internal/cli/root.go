package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/MjxUpUp/Forge/internal/docsconsistency"
	"github.com/MjxUpUp/Forge/internal/projectroot"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "forge",
	Short: "AI 开发质量门禁管道",
	Long: `Forge — AI 开发质量门禁引擎

Forge 是 coding agent 循环的验证与状态层：门禁由显式命令推进，不依赖 hook。
在 AI 生成的代码进入仓库前，用可执行判据与证据链确认「做对了」。

快速开始:
  forge init              在当前仓库声明契约（只写仓库内产物）
  forge next              给出当前唯一该做的下一步
  forge status            查看任务与门禁状态

文档: https://github.com/MjxUpUp/Forge`,
	// 静默 cobra 自己的错误/usage 打印：Execute 已自行向 stderr 打一行错误，
	// cobra 默认行为会让每次失败都 dump 完整 usage + 重复一行 "Error: ..."，
	// 污染包装 forge 的 agent 宿主 stderr。
	SilenceErrors: true,
	SilenceUsage:  true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// 自愈 npm 的脆弱 Windows sh 垫片（依赖 coreutils），让 POSIX-shell
		// 宿主能把 `forge` 解析到真实二进制。
		healNpmShimIfNeeded()

		// init 命令跳过 auto-sync（项目尚不存在）
		return nil
	},
}

func init() {
	// 能反查 cobra 树检测文档里的 forge 命令 drift。回调打破 cli ↔ taskpipeline 循环：
	// docsconsistency 不 import cli，taskpipeline import docsconsistency 调 DriftedInProject。
	docsconsistency.RegisterCommandTree(func() *cobra.Command { return rootCmd })
	// drift advisory 版本提示的版本来源（docsconsistency 不能 import cli；回调惰性
	// 读取，SetVersion 的 ldflags 注入顺序不影响）。
	docsconsistency.RegisterVersion(func() string { return rootCmd.Version })
}

// SetVersion sets version info injected at build time via -ldflags.
//
// SetVersion 设置构建期经 -ldflags 注入的 version 信息。
func SetVersion(v, c, d string) {
	rootCmd.Version = v
	if v != "dev" {
		rootCmd.Version = fmt.Sprintf("%s (commit: %s, built: %s)", v, c, d)
	}
}

// hardExitError 是「结论走进程退出码而非 stderr 散文」的命令哨兵（docs lint：
// 硬失败 ⇒ exit 1）。从 RunE 返回它（而非在 RunE 里 os.Exit）让 cobra 的 defer
// 清理与 Execute 的 panic 恢复盘保持生效——os.Exit 跳过所有 defer，旧的 RunE 内
// 退出等于裸奔。Execute 把它映射为 os.Exit(1) 且不额外打印：命令已输出自己的
// 结论（历史分支 HookBlockError 已随阶段 D 删除）。
//
// 退出码契约统一为 1：门禁/检查的「未通过」结论与普通错误一样退出 1；
// 2 只留给内部崩溃（panic，见 Execute 的 recover）。
type hardExitError struct{}

func (e *hardExitError) Error() string { return "hard failure (exit 1)" }

// errHardExit 是「硬失败 ⇒ exit 1」退出码契约的共享哨兵实例（change verify/check、
// docs lint、compat report 等以退出码传达「未通过」结论的命令）。
var errHardExit error = &hardExitError{}

// straySubcommand 预检「非可执行父命令 + 多余位置参数」：cobra 对这类输入
// 打印帮助并返回 nil（退出码 0），脚本会把拼错的子命令当成成功。返回父命令
// 路径与首个多余 token；无可疑输入时两者皆空。可执行叶子命令的多余参数
// （如 `change verify abc`）交给命令自己处理，不在此拦截。
func straySubcommand(args []string) (parent, token string) {
	cmd, rest, err := rootCmd.Find(args)
	if err != nil || cmd == nil || cmd == rootCmd || cmd.Runnable() || !cmd.HasSubCommands() {
		return "", ""
	}
	for _, a := range rest {
		if strings.HasPrefix(a, "-") {
			continue
		}
		return cmd.CommandPath(), a
	}
	return "", ""
}

func Execute() {
	// graceful degradation (resilience §2.6 模式7 fail-open)：panic 时输出诊断到 stderr +
	// exit 2，保证 forge CLI 永不裸奔。dogfood 1.1：forge CLI panic 后偶发空 stdout 致
	// 解析端 EOF（DevWorkbench 159 次）。panic recovery 是 forge 侧收口——agent 看到
	// exit 2 + stderr 诊断而非静默崩溃。stdout 不输出（避免污染各命令输出语义）。
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "forge: internal panic: %v\n", r)
			// 退出码语义：门禁/检查的「未通过」统一退出 1（见 hardExitError），
			// 2 只表示内部崩溃——崩溃必须读作基础设施故障，而不是门禁裁决。
			os.Exit(2)
		}
	}()
	if parent, token := straySubcommand(os.Args[1:]); token != "" {
		fmt.Fprintf(os.Stderr, "forge: unknown command %q for %q\n", token, parent)
		os.Exit(1)
	}
	if err := rootCmd.Execute(); err != nil {
		// 以退出码传达结论的命令（硬失败）：结论已由命令自身打印，此处不再回显。
		// 退出码统一为 1——硬失败与普通错误同码，2 只留给内部崩溃（panic）。
		var hex *hardExitError
		if errors.As(err, &hex) {
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func findProjectRoot() (string, error) {
	return projectroot.Find()
}
