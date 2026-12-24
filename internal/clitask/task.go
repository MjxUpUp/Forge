package clitask

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/hostcap"
	"github.com/MjxUpUp/Forge/internal/projectroot"
	"github.com/MjxUpUp/Forge/internal/taskcontext"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
	"github.com/MjxUpUp/Forge/internal/toolusage"
	"github.com/MjxUpUp/Forge/internal/util"
	"github.com/MjxUpUp/Forge/internal/worktree"
	"github.com/spf13/cobra"
)

func init() {

	Root.AddCommand(taskStartCmd)
	Root.AddCommand(taskStatusCmd)
	Root.AddCommand(taskGateCmd)
	Root.AddCommand(taskVerifyAcceptanceCmd)
	Root.AddCommand(taskCompleteCmd)
	Root.AddCommand(taskAbortCmd)
	Root.AddCommand(taskScoreCmd)
	Root.AddCommand(taskListCmd)
	Root.AddCommand(taskScopeCmd)
	Root.AddCommand(taskOverrideCmd)
	Root.AddCommand(taskImpactCmd)
	taskScopeCmd.AddCommand(taskScopeAddCmd)
	taskScopeCmd.AddCommand(taskScopeShowCmd)

	taskStartCmd.Flags().String("title", "", "任务标题")
	// StringArray（非 StringSlice）：cobra/pflag 的 StringSlice 默认按逗号切分，会把
	// 含逗号的命令拆坏；StringArray 每个 --accept 整条不切。验收标准是完整"run :: expected"串。
	taskStartCmd.Flags().StringArray("accept", nil, `验收标准（可重复 --accept）：格式 "run :: expected"（expected=输出子串）或裸 "run"（只看退出码 0）。forge task verify-acceptance 实跑回扣。run 为 go test 且带 expected 而未加 -v 时自动补 -v（否则无 PASS 行永不匹配）`)
	// v2 结构化断言（spec-as-gate L2 P1）：--assert 附属于同命令中 preceding --accept 的条目；
	// file-changed/file-untouched 型可独立出现（无 Run，判定任务 diff）。声明期校验拒绝叙述性。
	taskStartCmd.Flags().StringArray("assert", nil, `v2 结构化断言（可重复 --assert）：格式 "type:arg :: expected"，附属于同命令中 preceding --accept；file-changed/file-untouched 可独立出现（无 Run）。类型：exit（期望退出码）|contains|not-contains（输出子串）|file-changed|file-untouched（glob 对任务 diff）`)
	// 批量考卷声明：YAML 一次声明全部条目（含断言），键与任务状态 JSON 一致。
	taskStartCmd.Flags().String("accept-file", "", `验收标准 YAML 文件（批量声明）：顶层 criteria:，每条 run/expected/assertions[type/arg/expected]；与 --accept 同层级、按三元组去重合并`)
	// 先红后绿（red-first-evidence）：红判据在开工时实跑一次并保留退出码，
	// complete 据此核对「先失败过、现在通过」——不猜 git 顺序也能核对先后。
	taskStartCmd.Flags().StringArray("accept-red", nil, `先失败证明（可重复 --accept-red）：实现前应当失败的判据，格式 "run" 或 "run :: 说明"。开工时实跑一次并把退出码记进任务状态；task complete 要求它开工时确实失败、失败是因为测试跑过并断言失败（找不到测试文件、找不到模块、命令超时都不算，开工时会提示）、且同一 run 的 --accept 判据现在通过。命令最多运行 15 秒，超时不算红。Go 测试编译失败（[build failed]）时不拦：从输出上分不清是测试引用了尚未实现的符号，还是别的编译错误。这样的红记录只能证明测试编译不过，登记前请确认失败的原因是前者`)
	taskStartCmd.Flags().Bool("allow-green", false, `允许 --accept-red 判据在开工时已经通过（回归修复等场景）；会记进任务状态，complete 不再要求红记录`)
	taskStartCmd.Flags().String("red-first-waived", "", `行为类改动不做先失败证明的显式豁免理由（B2）：写进任务状态供评审查看。空 = 未豁免，task complete 要求行为类任务登记 --accept-red`)
	taskStartCmd.Flags().String("agent", "", `实现者身份（子 agent id）。记录进任务状态，供 review pass 校验「评审者 ≠ 实现者」；不传则交付单披露「未记录实现者」`)
	taskStartCmd.Flags().Bool("allow-empty-criteria", false, `允许带 --change 启动但零验收判据（留痕例外；默认拒绝——判据要写在实现之前）`)
	// held-out 套件（SpecBench 双套件思想）：保留集不进 TaskState（task status 不展示），
	// 登记到 DataDir 侧车；可见验收全过而 held-out 挂 = test-generalization gap。
	taskStartCmd.Flags().String("heldout", "", `held-out 保留验收集（文件路径，每行一条 "run :: expected"，# 注释）：登记进 DataDir 侧车不进任务状态；verify-acceptance 与 task-complete 实跑，可见全过而保留集挂即 BLOCKED（SpecBench gap 形态）`)
	// PlanScope：开工前声明计划改动的文件白名单（规划前置 → 可度量契约）。
	// 支持精确路径/glob/目录前缀。advisory：实改超出声明记
	// scope-drift（checklog），不阻塞（变更影响分析召回率仅 ~44%，scope 是 prediction 非 contract）。
	taskStartCmd.Flags().StringArray("scope", nil, `计划改动文件白名单（可重复 --scope）：精确路径 internal/cli/task.go / glob internal/cli/*.go / 目录前缀 internal/cli。开工前声明，advisory 检测 scope-drift；中途可用 forge task scope add 追加`)
	// 接续真相源 flags（continuity）：把 goal/plan/发起工具随 task start 持久化进 TaskState，
	// 供 forge task resume 跨会话/跨工具拉回。复用 --scope/--accept 的「start 持久化」模式。
	taskStartCmd.Flags().String("kind", "", "任务类型：code（默认，走 2 道门禁）| generic（不走门禁，调研/设计/纯接续任务，complete 只记事实）| task（小修标记：不绑 change，仍走两道门禁）")
	taskStartCmd.Flags().String("goal", "", "目标叙述（为什么做，可多行；比 title 一行标题更丰富，持久化供 resume 拉回）")
	taskStartCmd.Flags().String("change", "", "关联 change id：读 spec/changes/<id>/goal.md 作为 goal 契约（五段式，钉内容哈希，implement 门禁校验）")
	taskStartCmd.Flags().String("goal-file", "", "goal 契约文件（仓库内路径，五段式：Objective/Why/Constraints/Out of Scope/Check；与 --change 互斥）")
	taskStartCmd.Flags().String("tier", "", "方案档位：none（直接改）| mini（小方案）| full（完整方案）；与硬触发器推导档位取较高者（advisory）")
	taskStartCmd.Flags().String("tier-reason", "", "声明档位低于硬触发器要求时的下调理由（落审计；无理由则取较高档）")
	taskStartCmd.Flags().String("plan-file", "", "计划正文 markdown 文件路径（读取存入 task.Plan，供 resume 拉回）")
	taskStartCmd.Flags().String("origin-tool", "", "发起工具（pi/claude-code/opencode/codex/cursor），默认从环境探测")
	taskStartCmd.Flags().String(`parent`, ``, `父任务 ref（建立子任务→父任务关系，subtask 拆解）`)
	// Delegation flags（多 agent 任务分派）：创建时即把任务交给指定 agent（offered 起步），
	// 编排器 fan-out；--depends-on 串依赖图（fan-in 顺序）。worker 侧用 forge task assign/
	// claim/deliver 推进 offered→claimed→delivered 生命周期。
	taskStartCmd.Flags().String(`assignee`, ``, `分派给指定 agent（如 kimi/reasonix/cursor），任务创建即 offered；建议配合 --role 说明角色`)
	taskStartCmd.Flags().String(`role`, ``, `分派角色（如 frontend/backend/testing），随 --assignee 记入 Assignment.Role`)
	taskStartCmd.Flags().StringArray(`depends-on`, nil, `依赖的上游 task ref（可重复 --depends-on）：本任务等待它们 delivered 后再开工；支持 key:ref 跨仓依赖（key 须为本 repo 所属 workspace 的成员）`)
	// Per-task 僵尸 TTL 覆盖（设计 §3/§9 --ttl）：需按自己的时钟失联的分派——比全局 7d 默认更快
	//（短时效）或更慢（长跑任务）——设此项。零（不带 flag）保持全局常量，完全向后兼容。
	// health.effectiveTTL 读取它。
	taskStartCmd.Flags().Duration(`ttl`, 0, `每任务僵尸 TTL，覆盖全局 7d 默认（如 24h/30m/72h）；0=用全局（向后兼容）。offered/claimed/input-required 超此时长无活动即标僵尸`)
	taskStartCmd.Flags().String(`ref`, ``, `任务引用（如 feat/add-auto-branch），默认从分支名推断`)
	taskStartCmd.Flags().String("from-issue", "", "外部 issue URL（linear/github），解析为 task.ExternalOrigin 锚定外部 issue（衔接 spawn 式编排器）")
	taskStartCmd.Flags().Bool("branch", false, "从 main/master 创建新分支并切换（ref 作为分支名）。需要干净的工作树：有未提交的改动时拒绝执行，不会建分支")
	taskStartCmd.Flags().Bool("worktree", false, "在 repo 树外为此任务创建独立 worktree+分支+绑定（multi-task-concurrency L4；需 --ref）")
	taskStartCmd.Flags().String("base", "", "--worktree 的基线 ref（默认主线 main/master）")
	taskStartCmd.Flags().String("wt-dir", "", "--worktree 的父目录（默认 <repo 父目录>/<repo 名>-wt/）")
	taskStartCmd.Flags().Bool("json", false, "JSON 格式输出")
	taskStatusCmd.Flags().Bool("json", false, "JSON 格式输出")
	taskStatusCmd.Flags().String("ref", "", "指定任务引用（不依赖分支检测）")
	taskGateCmd.Flags().Bool("silent", false, "静默模式（仅返回退出码）")
	taskVerifyAcceptanceCmd.Flags().Bool(`trust-foreign`, false, `受信外来验收命令（task import 带入）：确认已人工审阅命令清单后执行，首次受信运行清除外来标记`)
	taskVerifyAcceptanceCmd.Flags().String("ref", "", "指定任务引用（不依赖活跃任务检测）")
	taskGateCmd.Flags().String("ref", "", "指定任务引用（不依赖分支检测）")
	taskCompleteCmd.Flags().String("ref", "", "指定任务引用（不依赖分支检测）")
	taskAbortCmd.Flags().String("ref", "", "指定任务引用（不依赖分支检测）")
	taskAbortCmd.Flags().Bool("json", false, "JSON 格式输出")
	taskAbortCmd.Flags().Bool(`cascade`, false, `一并 abort 所有依赖此任务的 task（传递闭包，清除死链）`)
	taskAbortCmd.Flags().Bool(`detach-deps`, false, `从依赖此任务的 task 的 DependsOn 移除该边（解除依赖，保留依赖方任务）`)
	taskScoreCmd.Flags().String("ref", "", "指定任务引用（不依赖分支检测）")
	taskScoreCmd.Flags().Bool("json", false, "JSON 格式输出")
	taskScoreCmd.Flags().Bool("history", false, "显示所有已完成任务的事实清单历史")
	taskListCmd.Flags().Bool("json", false, "JSON 格式输出")
	taskListCmd.Flags().Bool("timeline", false, "按会话时间线显示所有任务")
	taskListCmd.Flags().Bool("open", false, "只列未完成任务（带标题/门禁进度/下一步/阻塞/派活状态/最后活动），供用户挑选要接续哪个；可配 --workspace / --all-projects")
	addScopeFlags(taskListCmd)
	taskOverrideCmd.Flags().String("ref", "", "任务 ref（默认当前活跃任务）")
	taskOverrideCmd.Flags().String("acceptance-gate", "", `设为 disable 跳过 task-complete 的 acceptance pre-flight 门禁`)
	taskOverrideCmd.Flags().String("red-first", "", `设为 disable 跳过「先失败证明无效」这一项拒绝（红记录没有跑到测试）。必须同时用 --reason 写明理由；红记录没有转绿等其他检查照常进行`)
	taskOverrideCmd.Flags().String("reason", "", `--red-first disable 或 --goal-contract disable 的理由（必填）：写进审计记录和交付单，供评审查看`)
	taskOverrideCmd.Flags().String("goal-contract", "", `设为 disable 跳过「goal 契约在任务启动后被改动或读不到」这一项拒绝。必须同时用 --reason 写明理由；不能与 --red-first 同时设置`)
	taskListCmd.Flags().Bool("plan-conversion", false, "输出 plan-first advisory 转化率报告（已发/已转化/未转化/未发有方案四计数）")
	taskScopeAddCmd.Flags().String("ref", "", "指定任务引用（不依赖活跃任务检测）")
	taskImpactCmd.Flags().String(`level`, ``, `跨仓影响级别：none（纯本仓）| multi（波及其他 repo）——必填`)
	taskImpactCmd.Flags().StringArray(`repo`, nil, `受影响的项目 key（可重复 --repo；仅 level=multi 携带，none 下忽略）`)
	taskImpactCmd.Flags().String(`note`, ``, `影响说明（自由文本，供 review 阅读）`)
	taskImpactCmd.Flags().String(`ref`, ``, `任务 ref（默认当前活跃任务）`)
}

// CommitBestEffort is the seam for the cli-side harness commit hook: completion
// paths call it best-effort after state transitions; the cli registrar injects
// HarnessCommitBestEffort (session semantics don't belong to the executor).
//
// CommitBestEffort 是 cli 侧 harness 提交钩子的接缝：完成路径在状态迁移后
// best-effort 调用；由 cli 注册器注入 HarnessCommitBestEffort（会话语义不属于
// 执行器包——clitask 不 import cli，反向成环）。默认 no-op 兜底（best-effort
// 语义下未注入即无钩子），进程内单测不经注册器也安全——裸 nil 会 panic。
var CommitBestEffort = func(reason string) {}

// Root is the `forge task` parent command (task lifecycle + quality gates).
//
// Root 是 `forge task` 父命令（任务生命周期 + 质量门禁）。
var Root = &cobra.Command{
	Use:   "task",
	Short: "任务级质量管道管理",
	Args:  cobra.NoArgs,
	Long: `forge task 管理任务级质量门禁。

每个开发任务走 2 道门禁：实现（task-implement）→ 完成（task-complete）。
review pass 是 complete 的硬前置；任务上下文自动从 git 分支名推断。`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return fmt.Errorf("未知的 task 子命令 %q（forge task --help 看可用子命令；已删除的门禁命令会直接报错而不是静默成功）", args[0])
		}
		return cmd.Help()
	},
}

var taskStartCmd = &cobra.Command{
	Use:   "start [--title <title>] [--ref <ref>]",
	Short: "开始任务（自动检测分支上下文）",
	RunE:  runTaskStart,
}

var taskStatusCmd = &cobra.Command{
	Use:   "status [--json]",
	Short: "查看当前任务门禁状态",
	RunE:  runTaskStatus,
}

var taskGateCmd = &cobra.Command{
	Use:   "gate <gate-id> [--silent]",
	Short: "验证单道任务门禁",
	Args:  cobra.ExactArgs(1),
	RunE:  runTaskGate,
}

var taskVerifyAcceptanceCmd = &cobra.Command{
	Use:   "verify-acceptance [--ref <ref>] [--trust-foreign]",
	Short: "实跑验收标准并记 deterministic 证据（spec-as-gate）",
	Long: `forge task verify-acceptance 实跑 task start --accept 登记的每条验收标准（Run 命令），
按"退出码 0 + Expected 子串"判定，回填 Passed/Output，并记 checklog:acceptance（deterministic）。
把 dev-workflow Plan 的 "Run: <cmd>, Expected: <out>" 验收标准从 plan 文本变成不可伪造的实跑证据，
对冲 agent 自述"满足验收"但没真跑的盲区。

验收命令若来自 task import（外来标记），首次执行前须人工审阅命令清单并加
--trust-foreign 显式受信——外来命令串是可任意执行的载荷，不审阅就跑等于把执行权交给 bundle 作者。`,
	RunE: runTaskVerifyAcceptance,
}

var taskCompleteCmd = &cobra.Command{
	Use:   "complete",
	Short: "标记任务完成（跑门禁、记完成事实）",
	RunE:  runTaskComplete,
}

var taskAbortCmd = &cobra.Command{
	Use:   "abort [--ref <ref>] [--cascade|--detach-deps]",
	Short: "中止并删除任务（清理 ghost/卡住任务，不产出完成事实）",
	RunE:  runTaskAbort,
}

var taskScoreCmd = &cobra.Command{
	Use:   "score [--json] [--history]",
	Short: "查看任务完成事实（判据/红先绿/评审轮次/逃生）",
	RunE:  runTaskScore,
}

var taskListCmd = &cobra.Command{
	Use:   "list [--json] [--open [--workspace|--all-projects]]",
	Short: "列出所有任务",
	RunE:  runTaskList,
}

// taskScopeCmd 是 PlanScope 白名单的管理入口（规划前置 → 可度量契约）。
// add：中途追加（分层、可修正的定位——规划不是一次锁死）。
// show：查看声明 + 实时 scope-drift（实改态 vs 声明态差集，advisory）。
var taskScopeCmd = &cobra.Command{
	Use:   "scope",
	Short: "管理计划改动白名单（PlanScope，advisory scope-drift）",
}
var taskScopeAddCmd = &cobra.Command{
	Use:   "add <glob> [<glob>...] [--ref <ref>]",
	Short: "追加计划改动文件到白名单（支持中途迭代；--ref 指定任务）",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runTaskScopeAdd,
}
var taskScopeShowCmd = &cobra.Command{
	Use:   "show",
	Short: "查看声明的白名单 + 实时 scope-drift",
	RunE:  runTaskScopeShow,
}
var taskOverrideCmd = &cobra.Command{
	Use:   `override [--acceptance-gate disable] [--red-first disable --reason "<理由>"] [--goal-contract disable --reason "<理由>"]`,
	Short: "设置 per-task 逃生舱（优先全局 env，不污染他任务；有效的开关都会降 evidence 强度到 Weak，重证据按证据缩放豁免）",
	Long: `设置 per-task 逃生舱（优先全局 env，不污染他任务）。

有效的开关（三者都会把任务的证据强度封顶为 Weak；证据很多时可按证据缩放豁免）：
  --acceptance-gate disable                      跳过完成门禁的验收前置
  --red-first disable --reason "<理由>"          跳过「先失败证明无效」这一项拒绝
  --goal-contract disable --reason "<理由>"      跳过「goal 契约被改动或读不到」这一项拒绝`,
	RunE: runTaskOverride,
}

// 即「phase 爆炸」反模式（一个 plan 拆成 N 个 task 各跑全套门禁）。仅 advisory
// （不阻塞）。无需告警时返 ""（少于 3、未知 session 或出错）。
func phaseExplosionWarning(root, sessionID, currentRef string) string {
	if sessionID == "" {
		return ""
	}
	existing, err := taskpipeline.ListTaskStates(root)
	if err != nil {
		return ""
	}
	sameSessionActive := 0
	for _, t := range existing {
		if t.SessionID == sessionID && t.CompletedAt == nil && t.TaskRef != currentRef {
			sameSessionActive++
		}
	}
	if sameSessionActive >= 3 {
		return fmt.Sprintf("[forge] WARN: Phase 爆炸风险 — session %s 已有 %d 个并行未完成 task，考虑合并为单任务", sessionID, sameSessionActive)
	}
	return ""
}

// nonGitTaskWarning 是项目非 git 仓库时 `task start` 打印的降级模式提示。
// forge 设计上 git-optional——门禁照常过、`complete` 照常记完成事实——但 agent 须
// 知道哪些事实会缺口（改动面），免得把「读不出」当成管道坏了。提到 `abort`：用户
// 不想继续的降级任务正是 abort 存在的场景。
func nonGitTaskWarning() string {
	return "⚠️ 当前项目不是 git 仓库。forge 以降级模式运行：门禁照常通过、任务可完成，但改动面事实将不可用：\n" +
		"  - 变更范围 (scope)：无 git diff，读不出改了哪些文件\n" +
		"如需完整质量保障，执行 `git init`（任务流程本身可继续）。任务无法推进或临时放弃时用 `forge task abort --ref <ref>` 清理。"
}

// artifactStartHint 渲染 task start 的开工提示：只有钉了 change 契约时才提示
// 「以 change 产物为准」。产物链检查已随 2.0 移除，不再预告「预期节点未登记」。
func artifactStartHint(_ string, state *taskpipeline.TaskState) string {
	if state != nil && state.GoalContract != nil && state.GoalContract.Change != "" {
		return "提示：本任务已钉 change 目标契约（" + state.GoalContract.Change + "）——task 级产物链可省略，以 change 产物为准"
	}
	return ""
}

// detectOriginTool 返回任务的发起工具（声明式真相，区别于 SessionRecord.AgentType 的目录探测弱信号）。
// 探测顺序：explicit（--origin-tool）> FORGE_AGENT（runHook 把解析出的 --agent 值注入，
// 使 kimi/windsurf 上 hook 派生的 forge 进程知道自己的 host）> CLAUDE_CODE_SESSION_ID
// （claude-code）。跨工具接续时让 task 记录「谁起的头」，其他 host 接续时用
// forge task attach 追加自己的 session+工具。
// DetectOriginTool normalizes an explicit --origin-tool value (empty → auto).
//
// DetectOriginTool 归一显式 --origin-tool 值（空 → auto）。
func DetectOriginTool(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if agent := os.Getenv("FORGE_AGENT"); agent != "" {
		return agent
	}
	// 宿主注入的 shell env（目前仅 claude-code 的 CLAUDE_CODE_SESSION_ID）——
	// 注册表驱动，见 hostcap.Host.ShellSessionEnv。
	if host, _ := hostcap.ProbeShellIdentity(); host != "" {
		return host
	}
	return ""
}

// resolveOriginTool 是 detectOriginTool 加最终归因回落：hook 分发器写入的
// last-session 指针。在 kimi/codex/cursor/... 的 Bash 工具里跑的 forge 命令
// 不带任何身份 env（它们的 shell 是裸的），故没有本函数这些任务/会话锚定全部
// 无归属——本仓 20 个任务里 9 个 OriginTool 为空（2026-08 审计）。指针有新鲜
// 度门控（taskpipeline.RecentHookSession），过期活动不会错标人类的手动终端
// 操作。
// ResolveOriginTool resolves the effective origin tool: explicit flag wins,
// then host detection.
//
// ResolveOriginTool 解析生效的 origin 工具：显式 flag 优先，其次 host 探测。
func ResolveOriginTool(root, explicit string) string {
	if tool := DetectOriginTool(explicit); tool != "" {
		return tool
	}
	if _, agent, ok := taskpipeline.RecentHookSession(root); ok {
		return agent
	}
	return ""
}

// recordStartEscape 在 task start 当场记录一条实际生效的豁免逃生记录（--allow-green /
// --allow-empty-criteria）。写失败只警告不阻断 start——与其它审计记录同款。
// 逃生记录由调用方用 EscapeHatchEntry 构造（门禁名写在调用点，便于对账扫描）。
func recordStartEscape(cmd *cobra.Command, root string, row *checklog.Entry, sid, taskRef string) {
	row.TaskRef = taskRef
	row.SessionID = sid
	if err := checklog.Record(root, row); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warn: 记录逃生审计（%s）失败: %v\n", checklog.EscapeGateOf(row), err)
	}
}

func runTaskStart(cmd *cobra.Command, args []string) error {
	// --invariant 校验前置到一切副作用之前（P3 审查 #2）：原位置在 --branch 切分支
	// 与 --worktree 之后，非法 invariant 报错时分支已建且重试带 --branch 会因
	// "can only be used on main/master" 失败——校验必须发生在任何状态改变前。
	if invRaw, _ := cmd.Flags().GetStringArray("invariant"); len(invRaw) > 0 {
		for _, v := range invRaw {
			if err := ValidateInvariant(v); err != nil {
				return err
			}
		}
	}

	root, err := projectroot.Find()
	if err != nil {
		return err
	}

	explicitRef, _ := cmd.Flags().GetString("ref")
	title, _ := cmd.Flags().GetString("title")
	createBranch, _ := cmd.Flags().GetBool("branch")
	useWorktree, _ := cmd.Flags().GetBool("worktree")

	kind, _ := cmd.Flags().GetString("kind")
	switch kind {
	case "", "code", tasktypes.TaskKindGeneric, tasktypes.TaskKindTask:
	default:
		return fmt.Errorf("task: --kind 只支持 code|generic|task，收到 %q", kind)
	}
	changeID, _ := cmd.Flags().GetString("change")
	if gerr := guardEntryRouting(root, changeID); gerr != nil {
		return gerr
	}

	// goal 契约（task-goal-contract）：在任何磁盘副作用（worktree/分支）之前解析并校验，
	// 避免"worktree 建好了、分支切过去了才发现 goal.md 没填完"的半副作用。
	// 路径按仓库根解析；worktree 与主检出同仓，goal.md 的相对路径两边一致。
	goalContract, goalSummary, gerr := resolveGoalContract(cmd, root)
	if gerr != nil {
		return gerr
	}

	// --worktree (multi-task-concurrency §7, L4): create the isolated workspace FIRST,
	// then run the whole start flow rooted there — task state lands in the shared DataDir
	// (worktrees share the project key by design), the binding anchors the NEW path, and
	// the session pointer is unchanged. The created worktree is deliberately kept on any
	// later failure (宁留勿删): the guidance line tells the user how to clean up.
	//
	// --worktree（multi-task-concurrency §7，L4）：先建隔离 workspace，再以它为根跑
	// 整个 start 流程——任务状态落共享 DataDir（worktree 按设计共享 project key），
	// 绑定锚定【新】路径，会话指针不变。后续步骤失败时刻意保留 worktree（宁留勿
	// 删）：指引行告知用户如何清理。
	if useWorktree {
		// --worktree 自带分支创建（createTaskWorktree 内的 deriveBranchName）；
		// 与 --branch 组合必在 worktree 副作用【之后】命中主检出守卫而失败，
		// 留下孤儿 worktree。在任何磁盘副作用前拒绝该组合。
		if createBranch {
			return fmt.Errorf("--worktree 与 --branch 互斥：--worktree 自带任务分支创建（可用 --wt-dir/--base 定制），无需 --branch")
		}
		base, _ := cmd.Flags().GetString("base")
		wtDir, _ := cmd.Flags().GetString("wt-dir")
		wtRoot, werr := createTaskWorktree(root, explicitRef, base, wtDir)
		if werr != nil {
			return werr
		}
		// P2-A：契约必须与门禁读的是同一份内容。worktree 从 base 检出，主检出里
		// 未提交的 goal.md 不在其中——提前钉主检出内容会让 task-implement 在用户
		// 什么都没改时误报「启动后被修改」。这里以 wtRoot 重新解析；读不到就回滚
		// 刚建的 worktree/分支再报错，不留半副作用。
		if goalContract != nil {
			gc, sum, rerr := resolveGoalContract(cmd, wtRoot)
			if rerr != nil {
				discardTaskWorktree(root, explicitRef, wtDir, wtRoot)
				// base 缺省时由 worktreeBase 解析出真正基线；报错里必须给出
				// 具体分支名，否则「基于 ，」是用户唯一看到的指引里的硬伤。
				baseName := base
				if baseName == "" {
					baseName, _ = worktreeBase(root, base)
				}
				return fmt.Errorf("goal 契约在 worktree 里读不到（--worktree 基于 %s，主检出里未提交的 goal.md 不在其中）：%w；先把 goal.md 提交，或不用 --worktree", baseName, rerr)
			}
			goalContract, goalSummary = gc, sum
		}
		root = wtRoot
		// stdout belongs to the --json contract (machine-parseable only); human hints go to stderr.
		fmt.Fprintf(cmd.ErrOrStderr(), "worktree 已创建: %s（如本次启动失败可 git worktree remove 清理）\n", wtRoot)
		fmt.Fprintf(cmd.ErrOrStderr(), "下一步：cd %s 并重开窗口，或直接 forge task resume 接续\n", wtRoot)
	}

	// --branch：从 main/master 创建新分支并切过去。
	if createBranch {
		if explicitRef == "" {
			return fmt.Errorf("--branch requires --ref (e.g., --ref feat/add-auto-branch)")
		}
		// dogfood 发现 #6（2026-08-28，conventions-profile 会话审计）：--branch 此前
		// 直接校验 ref 本身，非惯例前缀 ref 被拒——与 --worktree 共享 deriveBranchName
		// 派生（feat/<ref 斜杠转连字>）。
		branchName, err := deriveBranchName(explicitRef)
		if err != nil {
			return err
		}
		detected := taskcontext.Detect(root)
		if !isMainBranch(detected.Branch) {
			return fmt.Errorf("--branch can only be used on main/master (current: %s)", detected.Branch)
		}
		// 工作树里有未提交的改动时不建分支。git checkout -b 会把这些改动原样带到新分支上，
		// 使用者以为它们还在 main 上，实际已经跟着切换过去了。这里直接拒绝，而不是把任务
		// 降级登记在 main 上：使用者明确要求了分支，悄悄换成「任务在 main 上」会让人在
		// 不知情的情况下把提交做到 main 上。检查发生在任何状态写入之前，拒绝没有副作用。
		// 拦的是「工作树不干净 + --branch」这一种命令组合，出路写在报错里。出路按实测写：
		// 只暂存不提交，工作树仍然算不干净；不带 -u 的 git stash 不会收走未跟踪的文件。
		if _, dirty := taskpipeline.GitBranchDirty(root); dirty {
			return fmt.Errorf("--branch 需要干净的工作树：当前有未提交的改动，没有创建分支 %s，任务也没有登记"+
				"（该检查首发即 blocked，依据见 docs/design/compat-commitments.md 第二节）。"+
				"出路（任选其一）：① 提交这些改动后重跑；② git stash -u 收走改动（含未跟踪的文件），结束后 git stash pop；"+
				"③ 改用 --worktree，在新的工作树里建分支，不动当前检出——不带 --change / --goal-file 时可以直接用；带着它们时要先把契约文件提交"+
				"（只暂存不提交、或不带 -u 的 git stash 都不行：工作树仍然算不干净）", branchName)
		}
		if err := createAndSwitchBranch(root, branchName); err != nil {
			return fmt.Errorf("failed to create branch: %w", err)
		}
	}

	var ctx *taskcontext.Context
	if explicitRef != "" {
		detected := taskcontext.Detect(root)
		ctx = &taskcontext.Context{
			Source:     "explicit",
			TaskRef:    explicitRef,
			Branch:     detected.Branch,
			Summary:    title,
			DetectedAt: detected.DetectedAt,
		}
	} else {
		ctx = taskcontext.Detect(root)
		if !ctx.IsSet() {
			return fmt.Errorf("no task context detected (on main/master branch). Use --ref to specify a task reference")
		}
		if title != "" {
			ctx.Summary = title
		}
	}

	// 检查 task 是否已存在。只有确证的 ErrNotExist 才落到创建路径——串号冲突
	//（两个 ref 折叠到同一文件名）必须中止，而不是被新任务的 SaveTaskState 覆盖。
	existing, err := taskpipeline.LoadTaskState(root, ctx.TaskRef)
	if err == nil && existing != nil {
		return fmt.Errorf("task %q already exists (started at %s). Use 'forge task status' to check progress",
			ctx.TaskRef, existing.StartedAt.Format("2006-01-02 15:04"))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("检查既有任务 %q 失败（可能是 ref 串号冲突，拒绝覆盖）: %w", ctx.TaskRef, err)
	}

	state := taskpipeline.NewTaskState(ctx)

	// 节点租约（sync-convergence.md §4）：开工即为本机认领任务——v1 仅 advisory，
	// fail-open（身份问题绝不阻塞开工）。
	taskpipeline.ClaimLeaseForCurrentNode(state)

	// 记录当前 HEAD 用于重复检测。
	state.HeadCommit = taskpipeline.GetHeadCommit(root)

	// 持久化验收标准（dev-workflow Plan 的 Run+Expected）：spec 不再随 plan 文本飘走，
	// verify-acceptance 据此实跑回扣。空则无验收标准（不影响流程）。
	if acceptRaw, _ := cmd.Flags().GetStringArray("accept"); len(acceptRaw) > 0 {
		state.Acceptance = taskpipeline.ParseAcceptance(acceptRaw)
	}

	// v2 结构化断言（spec-as-gate L2 P1）：--assert 挂到 preceding --accept 的条目
	//（file-* 型可独立），--accept-file 以 YAML 批量声明。声明期校验（ValidateAssertions）
	// 拒绝叙述性/越形断言——降级发生在声明时而非跑时失败后（与 --invariant 同门）。
	if assertRaw, _ := cmd.Flags().GetStringArray("assert"); len(assertRaw) > 0 {
		var asserts []taskpipeline.Assertion
		for _, s := range assertRaw {
			a, err := taskpipeline.ParseAssertion(s)
			if err != nil {
				return err
			}
			asserts = append(asserts, a)
		}
		attached, err := taskpipeline.AttachAssertions(state.Acceptance, asserts)
		if err != nil {
			return err
		}
		state.Acceptance = attached
	}
	if acceptFile, _ := cmd.Flags().GetString("accept-file"); acceptFile != "" {
		raw, err := os.ReadFile(acceptFile)
		if err != nil {
			return fmt.Errorf("读取 --accept-file %q 失败: %w", acceptFile, err)
		}
		cs, err := taskpipeline.ParseAcceptanceYAML(raw)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			return fmt.Errorf("--accept-file %q 无 criteria 条目", acceptFile)
		}
		state.Acceptance = taskpipeline.MergeAcceptance(state.Acceptance, cs)
	}
	if err := taskpipeline.ValidateAssertions(state.Acceptance); err != nil {
		return err
	}
	// 非 git 目录的诚实边界：file-* 断言判定任务 diff（git），无 git 时 file-changed 恒假、
	// file-untouched 恒真——声明期警告而非跑时静默误判。
	if !taskpipeline.IsGitRepo(root) {
		for _, c := range state.Acceptance {
			for _, a := range c.Assertions {
				if a.Type == tasktypes.AssertionTypeFileChanged || a.Type == tasktypes.AssertionTypeFileUntouched {
					fmt.Fprintf(cmd.ErrOrStderr(), "⚠️ 断言 %s:%s 依赖 git diff，而本目录不是 git 仓库——file-changed 将恒假、file-untouched 将恒真（forge 显式支持非 git 退化，但 file-* 断言在其中有界）\n", a.Type, a.Arg)
				}
			}
		}
	}

	// 析出不变量（vNext P3 三段工件之 instrument 段）：声明期校验（必须可执行），
	// 追加进 Acceptance——机器对账/freshness/complete pre-flight 全复用既有机制。
	if invRaw, _ := cmd.Flags().GetStringArray("invariant"); len(invRaw) > 0 {
		for _, v := range invRaw {
			if err := ValidateInvariant(v); err != nil {
				return err
			}
		}
		state.Acceptance = append(state.Acceptance, taskpipeline.ParseAcceptance(invRaw)...)
	}

	// held-out 验收套件（focus-batches §2a，SpecBench 双套件）：登记到 DataDir 侧车
	// 而非 TaskState——task status/trace 不展示，agent 常读的任务状态里看不到保留集。
	// verify-acceptance / task-complete 实跑并记 gap（可见全过而 held-out 挂 =
	// test-generalization gap，cheat-suspect）。
	if heldoutFile, _ := cmd.Flags().GetString("heldout"); heldoutFile != "" {
		raw, err := os.ReadFile(heldoutFile)
		if err != nil {
			return fmt.Errorf("读取 --heldout %q 失败: %w", heldoutFile, err)
		}
		var lines []string
		for _, l := range strings.Split(string(raw), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			return fmt.Errorf("--heldout 文件 %q 无有效条目（每行一条 \"run :: expected\"，# 注释）", heldoutFile)
		}
		if err := taskpipeline.SaveHeldout(root, state.TaskRef, taskpipeline.ParseAcceptance(lines)); err != nil {
			return fmt.Errorf("登记 held-out 套件失败: %w", err)
		}
	}

	// 持久化 PlanScope（开工前声明的计划改动白名单）：把规划前置变成可度量契约，
	// file-sentinel/task-guard 据此 advisory 检测 scope-drift。空则不检测（无声明=无偏差）。
	if scopeRaw, _ := cmd.Flags().GetStringArray("scope"); len(scopeRaw) > 0 {
		state.PlanScope = scopeRaw
	}

	// 接续真相源字段（continuity）：goal/plan/origin-tool 随 task start 持久化，使新会话
	// forge task resume 能秒级拉回完整上下文（不必 parse 靠纪律的 HANDOFF.md）。
	if kind, _ := cmd.Flags().GetString("kind"); kind != "" {
		state.Kind = kind
	}
	if goal, _ := cmd.Flags().GetString("goal"); goal != "" {
		state.Goal = goal
	}
	// 契约钉哈希；state.Goal 没被 --goal 填过时用 Objective 段做概览，
	// 让 task status/resume 一句话就能看到"为什么做"。
	if goalContract != nil {
		state.GoalContract = goalContract
		if state.Goal == "" {
			state.Goal = goalSummary
		}
	}
	// Per-task TTL 覆盖（设计 §3/§9 --ttl）：持久化进 state.TTL，使 health.effectiveTTL 按本任务自己
	// 的时钟标失联，独立于全局 7d 常量。零（无 --ttl）留 state.TTL 于零值回落——legacy 任务无行为变化。
	if ttl, _ := cmd.Flags().GetDuration("ttl"); ttl > 0 {
		state.TTL = ttl
	}
	// planAcceptanceAdded：--plan-file 提取后实际新增入库的条数（净增，扣除与显式 --accept
	// 去重的部分），仅供下方成功输出标注来源。用 merge 后的 len 差值而非提取前的 len(extracted)——
	// 后者在 --accept 共存时会数进去被去重丢弃的条目，误导用户以为它们进了 state。
	// --tier 先校验再写任何产物文件（审查轮：非法档位不得留下半登记的 specs）。
	tier, _ := cmd.Flags().GetString("tier")
	tierReason, _ := cmd.Flags().GetString("tier-reason")
	if err := taskpipeline.ValidateDesignTier(tier); err != nil {
		return err
	}
	if tierReason != "" && tier == "" {
		return fmt.Errorf("--tier-reason 只在声明 --tier 时有意义（下调理由须对应一个声明档位）")
	}
	planAcceptanceAdded := 0
	hasPlanInput := false
	if goal, _ := cmd.Flags().GetString("goal"); goal != "" {
		hasPlanInput = true
	}
	if goalContract != nil {
		hasPlanInput = true
	}
	if planFile, _ := cmd.Flags().GetString("plan-file"); planFile != "" {
		hasPlanInput = true
		planData, err := os.ReadFile(planFile)
		if err != nil {
			return fmt.Errorf("读取 --plan-file %q 失败: %w", planFile, err)
		}
		state.Plan = string(planData)
		// L6（multi-task-concurrency §9）：plan 同时作为首个 specs 产物落文件
		//（harness repo tracked），TaskState 持哈希引用（I5：文件拥有内容，状态只
		// 指向）。best-effort——产物写失败不阻断任务创建。
		if aref, aerr := taskpipeline.WriteArtifact(root, ctx.TaskRef, "plan", state.Plan); aerr == nil {
			aref.Source = taskpipeline.ArtifactSource(root, planFile)
			if state.SpecArtifacts == nil {
				state.SpecArtifacts = map[string]taskpipeline.ArtifactRef{}
			}
			state.SpecArtifacts["plan"] = aref
		}
		// 从 Plan markdown 自动提取验收标准（Run:/Expected: 块），消除把 plan 的 Run/Expected
		// 手抄到 --accept 的断口（dogfood：靠自觉手抄必漏；没抄时 acceptance advisory 零信号）。
		// 显式 --accept 优先，plan 提取按 (Run, Expected, Assertions) 三元组去重补充
		//（MergeAcceptance，L2 P1 起与结果匹配键同口径）。
		if extracted := taskpipeline.ParseAcceptanceFromPlan(state.Plan); len(extracted) > 0 {
			baseBefore := len(state.Acceptance)
			state.Acceptance = taskpipeline.MergeAcceptance(state.Acceptance, extracted)
			planAcceptanceAdded = len(state.Acceptance) - baseBefore
		}
	}
	// 产物链开工登记（artifact-chain-workflow.md §3 --artifact）：spec-kit 式「先写
	// spec 再开工」——既有产物读内容落 specs（WriteArtifact 归一 frontmatter+哈希），
	// 折引用进 state；并像 --plan-file 一样就地提取验收标准（产物编译成门禁的
	// start 侧入口；后续增量用 forge task artifact --extract）。
	if artifactRaw, _ := cmd.Flags().GetStringArray("artifact"); len(artifactRaw) > 0 {
		for _, spec := range artifactRaw {
			stage, path, ok := strings.Cut(spec, "=")
			stage, path = strings.TrimSpace(stage), strings.TrimSpace(path)
			if !ok || stage == "" || path == "" {
				return fmt.Errorf("--artifact 格式为 \"<stage>=<path>\"，got %q", spec)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("读取 --artifact %q 失败: %w", spec, err)
			}
			aref, aerr := taskpipeline.WriteArtifact(root, ctx.TaskRef, stage, string(data))
			if aerr != nil {
				// 审查 P2-4：写失败至少 stderr 一行——静默跳过会让用户以为登记成功。
				fmt.Fprintf(cmd.ErrOrStderr(), "⚠️ --artifact %q 登记失败（%v）\n", spec, aerr)
				continue
			}
			aref.Source = taskpipeline.ArtifactSource(root, path)
			if state.SpecArtifacts == nil {
				state.SpecArtifacts = map[string]taskpipeline.ArtifactRef{}
			}
			state.SpecArtifacts[stage] = aref
			// design 产物触点 → PlanScope（提案 W2.4）：上方 --scope 手工声明优先；
			// 须在下方档位推导之前——开工档位按触点算。
			if stage == "design" {
				taskpipeline.ApplyDesignTouchpoints(state, string(data))
			}
			if extracted := taskpipeline.ParseAcceptanceFromArtifact(string(data)); len(extracted) > 0 {
				taskpipeline.MarkExtractedTraces(extracted) // 记下哪些追溯来自产物，供重新提取时替换
				// 考卷层级（oracle-pipeline L1）：从产物提取的标准盖 spec-extract 层
				// ——考卷来自可评审/可签字的 spec 产物，强于裸 --accept。
				taskpipeline.StampAcceptanceSource(extracted, taskpipeline.AcceptanceSourceSpecExtract)
				baseBefore := len(state.Acceptance)
				state.Acceptance = taskpipeline.MergeAcceptance(state.Acceptance, extracted)
				planAcceptanceAdded += len(state.Acceptance) - baseBefore
			}
		}
	}
	// 方案档位（designtier.go，提案 W4.2）：声明档位与 PlanScope/触点推导档位取较高者；
	// 下调须带理由。开工即给提示，implement 首轮按实改文件复算并落 design-tier 行。
	if tier != "" || len(state.PlanScope) > 0 {
		derived, triggers := taskpipeline.DeriveDesignTier(root, state.PlanScope)
		d := taskpipeline.DecideDesignTier(tier, tierReason, derived, triggers)
		state.DesignTier = &d
		fmt.Fprintf(cmd.ErrOrStderr(), "ℹ️ %s\n", taskpipeline.FormatDesignTierAdvice(d))
	}
	// go test 人体工学（usage 日志修复）：`go test` 不带 -v 时输出没有 PASS 行，Expected
	// 写 "PASS" 永不匹配，agent 到 verify-acceptance 才发现——真实失败模式是 abort 重开
	// 任务。自动补 -v（只影响输出、退出码语义不变）并明示——绝不静默改写登记的命令。
	// Expected 为空（只看退出码）的命令不动：它们不需要 verbose 输出。
	if adjusted := taskpipeline.EnsureGoTestVerbose(state.Acceptance); len(adjusted) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "ℹ️ 验收命令自动补 -v（go test 无 -v 时输出无 PASS 行，Expected 子串永不匹配）：%s\n", strings.Join(adjusted, ", "))
	}
	// 考卷层级收口（oracle-pipeline L1）：start 时登记的全部标准（--accept/--invariant/
	// --plan-file 提取）盖 start 层——先于代码写成；上方 --artifact 提取的已就地盖
	// spec-extract（StampAcceptanceSource 只盖空值，不会覆盖）。
	taskpipeline.StampAcceptanceSource(state.Acceptance, taskpipeline.AcceptanceSourceStart)
	if parent, _ := cmd.Flags().GetString("parent"); parent != "" {
		state.ParentTaskRef = parent
	}
	originTool, _ := cmd.Flags().GetString("origin-tool")
	state.OriginTool = ResolveOriginTool(root, originTool)

	// 外部 issue origin：把 task 的来源从 branch 扩展到外部 issue（linear/github），
	// 衔接 spawn 式编排器（Symphony 类）——编排器拉起 run 时 task 天然关联 issue，不靠 branch 推断。
	if fromIssue, _ := cmd.Flags().GetString(`from-issue`); fromIssue != `` {
		state.ExternalOrigin = taskpipeline.ParseExternalOriginURL(fromIssue)
	}
	// 分派：创建时可选把本任务交给指定 agent。--assignee 驱动 AssignTo（无→offered）；
	// 编排器创建即 offered，工作方认领。--depends-on 持久化上游依赖图（fan-in 顺序）并做环检测
	// （经 AddDependency 强制 DAG）；task-verify/task-complete 门禁在上游全部交付前阻断（阶段3）。
	// 须在 OriginTool 设置之后运行，使 OfferedBy 记录真正的发起方。
	if assignee, _ := cmd.Flags().GetString(`assignee`); assignee != `` {
		warnIfUnknownAgent(cmd.ErrOrStderr(), assignee)
		role, _ := cmd.Flags().GetString(`role`)
		if err := state.AssignTo(assignee, role, state.OriginTool); err != nil {
			return fmt.Errorf(`分派失败: %w`, err)
		}
	}
	if deps, _ := cmd.Flags().GetStringArray(`depends-on`); len(deps) > 0 {
		// AddDependency 拒绝自引用及任何传递依赖指回本 task 的 ref（环会死锁环上 task）。lookup 为
		// DFS 载入各 ref 的 state；缺失 ref 此处容忍（边已记；门禁后把缺失当未交付），故对稍后创建
		// 的 task 的前向引用是允许的。
		//
		// 跨仓（key:ref，见 depref.go）：先做成员资格/存在性校验（fail-open——清单故障只警告）。
		// lookup 刻意对 key:ref 返回 nil，使环 DFS 绝不跨入他仓图（实时跨仓 DFS 需要跨 DataDir
		// 的全局图锁；跨仓环改由 doctor 检出）。本仓 ref 保持 workspace 之前的 DFS 行为不变。
		if err := validateDependsOnRefs(root, state.TaskRef, deps, cmd.ErrOrStderr()); err != nil {
			return err
		}
		lookup := func(ref string) *taskpipeline.TaskState {
			if key, _ := taskpipeline.SplitDepRef(ref); key != `` {
				return nil // 跨仓 ref 不做实时 DFS（见上注释）
			}
			st, err := taskpipeline.LoadTaskState(root, ref)
			if err != nil || st == nil {
				return nil
			}
			return st
		}
		if err := state.AddDependency(deps, lookup); err != nil {
			return fmt.Errorf(`依赖设置失败: %w`, err)
		}
	}

	// 取一次 session id——用于 scope active-task-ref 与 session record，让共享
	// checkout 上的并发 session 保持隔离。env 探测覆盖 claude-code（shell
	// env）与 hook 派生的 wrapper（FORGE_SESSION_ID）；在任何其他宿主的 Bash
	// 工具里发起的 forge 调用两者皆无，故回落到有新鲜度门控的 last-session
	// 指针——这把任务绑到真实宿主会话的 scoped 记录上，并使 active-task-ref
	// 的写读键与 hook 侧（按 stdin session id 读 scoped）一致，而非挤到并发
	// session 互相覆盖的 legacy 全局文件。
	sid := taskpipeline.CurrentSessionID()
	if sid == "" {
		if pointerSID, _, ok := taskpipeline.RecentHookSession(root); ok {
			sid = pointerSID
		}
	}

	// 确保 session 存在并把 task 链上去。
	session, err := taskpipeline.EnsureSession(root, sid)
	if err != nil {
		// Degrade without anchoring is fine, but silent — a missing SessionID later
		// suppresses phase-blast warnings and timeline bucketing; keep it attributable.
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to ensure session %q: %v\n", sid, err)
	} else {
		state.SessionID = session.SessionID
	}
	// 创建方 session 锚定（多向锚定起点；接手方 forge task attach 追加自己的）。必须在
	// EnsureSession 给 state.SessionID 赋值之后——此前 SessionID 仍为空，AddSession 永不被调用，
	// 创建方 session 漏锚定：多向锚定起点丢失，直到有人主动 resume/attach 才出现首条 SessionLink。
	if state.SessionID != "" {
		state.AddSession(state.SessionID, state.OriginTool)
	}

	// Phase 爆炸检测：同 session 下已有多个未完成 task 时提醒合并（advisory）。
	if session != nil {
		if w := phaseExplosionWarning(root, state.SessionID, ctx.TaskRef); w != "" {
			fmt.Fprintln(os.Stderr, w)
		}
	}

	// 判据先于实现（red-first-evidence F1）：带 --change 的任务必须在开工时就
	// 登记判据——change 的三份产物已经把「怎样算解决」写死在实现之前，这里只是
	// 把同一件事落到 task 考卷上；没有判据就开工等于「先做后编验收」。
	if agent, _ := cmd.Flags().GetString("agent"); strings.TrimSpace(agent) != "" {
		state.Implementer = strings.TrimSpace(agent)
	}
	allowEmptyCriteria, _ := cmd.Flags().GetBool("allow-empty-criteria")
	if err := requireCriteriaForChange(changeID, state.Acceptance, allowEmptyCriteria, state); err != nil {
		return err
	}
	// 本次开工真正生效的豁免逃生记录先攒着，等状态落盘成功后再写——否则后续校验或
	// SaveTaskState 失败时，任务没建成却留下孤儿的逃生记录，重试成功后会多算一次。
	var pendingStartEscapes []*checklog.Entry
	// --allow-empty-criteria 真正跳过了「带 --change 必须有判据」的拒绝：记一条
	// 逃生记录，让完成事实的逃生次数与逃生舱库存、交付单统计同源（触发了才算）。
	if state.AllowEmptyCriteria {
		pendingStartEscapes = append(pendingStartEscapes, checklog.EscapeHatchEntry(taskpipeline.EscapeGateEmptyCriteria, checklog.EscapeReasonOverride, state.TaskRef,
			"escape-hatch: 带 --change 启动但零验收判据（--allow-empty-criteria 显式留痕放行）"))
	}
	if waived, _ := cmd.Flags().GetString("red-first-waived"); strings.TrimSpace(waived) != "" {
		state.RedFirstWaived = strings.TrimSpace(waived)
	}

	// 先红后绿（red-first-evidence F2）：--accept-red 的每条命令在开工时实跑一次，
	// 把退出码连同 HEAD 记进任务状态。它是「实现前确实失败过」的唯一机械证据；
	// 已经通过的红判据默认拒绝（--allow-green 留痕放行，用于回归修复类任务）。
	if redRaw, _ := cmd.Flags().GetStringArray("accept-red"); len(redRaw) > 0 {
		allowGreen, _ := cmd.Flags().GetBool("allow-green")
		now := time.Now().UTC().Format(time.RFC3339)
		for _, r := range redRaw {
			run := strings.TrimSpace(strings.SplitN(r, "::", 2)[0])
			if run == "" {
				continue
			}
			code, out, _ := runPreflightCommand(root, run)
			// 「有没有跑到测试」在截断前的完整输出上判定：Output 只留前 300 字节，
			// 特征可能被截掉，统计行也可能在截断处之后。
			noTest := ""
			if code != 0 {
				noTest = redNeverReachedTestOnFullOutput(out)
				if noTest == "" && taskpipeline.RedNeverStarted(tasktypes.RedAttempt{Exit: code}) {
					noTest = taskpipeline.ReasonNotFinished
				}
				if noTest == "" && taskpipeline.RedPrintedNothing(tasktypes.RedAttempt{Exit: code, Output: out}) {
					noTest = taskpipeline.ReasonNoOutput
				}
			}
			state.RedAttempts = append(state.RedAttempts, tasktypes.RedAttempt{
				Run: run, Exit: code, Output: truncatePreflightOutput(out),
				Head: state.HeadCommit, At: now,
				// 命令失败时已经在完整输出上判断过，记下这一点：完成时据此不再重新判断。
				NoTestRan: noTest, TestRanJudged: code != 0,
			})
			if code == 0 && !allowGreen {
				return taskpipeline.BlockedErrorf("先失败证明不成立：%q 在开工时已经通过（exit 0）——它证明不了新行为先失败过。换成针对新行为的判据，或确认这是回归修复后用 --allow-green 显式留痕", run)
			}
			// --allow-green 真正豁免了「开工即通过」的红记录：记一条逃生记录（状态落盘后写）。
			if code == 0 && allowGreen {
				pendingStartEscapes = append(pendingStartEscapes, checklog.EscapeHatchEntry(taskpipeline.EscapeGateAllowGreen, checklog.EscapeReasonOverride, state.TaskRef,
					"--allow-green 豁免：开工时红判据已经通过（exit 0），没有有效的先失败证明；命令："+run))
			}
			// 失败了但没跑到测试（找不到测试文件、找不到模块、命令没有跑完）：这里只
			// 提示不拒绝——拒绝会让任务开不了工，而真正的闸门是 task complete 的
			// CheckRedFirst。当场说清楚，agent 不必等到完成任务时才发现这条记录无效。
			// 原因和恢复办法与 CheckRedFirst 的拒绝信息用同一段文字。
			if noTest != "" {
				fmt.Fprintf(os.Stderr, "warn: 先失败证明无效：%q 开工时失败了，但没有跑到测试——%s。这条记录在 task complete 时会被拒绝。%s\n", run, noTest, redRecordRecovery)
			}
		}
		state.AllowGreen = allowGreen
	}

	// 追加 task-started 边界事件，取代清空日志（multi-task-concurrency 设计 §5，L2 事件
	// 化）。旧 Clear 是破坏性截断，三个生产事故面：任务 B 开工抹掉在途任务 A 的证据链
	//（并发任务按设计共享项目 DataDir）；工具调用与状态写之间的崩溃断掉审计链；被清
	// 掉的内容跨机合并即丢失。读取侧本就按 TaskRef 过滤（checklog.LoadForTask /
	// LatestByCheckForSession、toolusage.LoadForTask），按边界事件分段既保住 Clear 防的
	// 那件事——新任务继承上一任务的证据——又不破坏任何东西。retention 清理（Clear 有
	// 用的那半）保留，非破坏性。
	recordAuditErr := func(err error, what string) {
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: %s 失败: %v\n", what, err)
		}
	}
	recordAuditErr(checklog.Record(root, &checklog.Entry{
		Check:   checklog.CheckTaskStarted,
		Passed:  true,
		Checked: true,
		Level:   checklog.LevelAdvisory,
		TaskRef: ctx.TaskRef,
		Detail:  fmt.Sprintf("task started: %s (branch %s)", state.Summary, state.Branch),
	}), "记录 task-started 边界事件")
	checklog.Prune(root)
	toolusage.Prune(root)
	// harness repo 批量提交（multi-task-concurrency §13 提交策略：任务边界触发，
	// 绝不逐 hook——延迟预算）。best-effort 静默。
	CommitBestEffort("task started: " + ctx.TaskRef)

	// 清理超过 retention 窗口的已完成 task state 文件，保持 DataDir/tasks/ 有界。
	// 与 log 归档同窗口，让 task 元数据与其 log 同步淘汰。best-effort：此处错误不致命。
	if days := util.RetentionDays("FORGE_LOG_RETENTION_DAYS", 30); days > 0 {
		taskpipeline.PruneOldTasks(root, time.Now().AddDate(0, 0, -days))
	}

	if n := emptyExpectedCount(state.Acceptance); n > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "ℹ️ %d 条验收标准没有期望输出（`::` 或无 expected）——只校验退出码；要校验输出写子串（匹配是 strings.Contains，不是正则）\n", n)
	}
	if err := taskpipeline.SaveTaskState(root, state); err != nil {
		return fmt.Errorf("failed to create task: %w", err)
	}
	// 任务状态已落盘：现在才写开工当场生效的豁免逃生记录（见上方 pendingStartEscapes）。
	for _, row := range pendingStartEscapes {
		recordStartEscape(cmd, root, row, sid, state.TaskRef)
	}

	// 标记为 active task（让 hook 检测无歧义）。
	// session-scoped，并发 session 不会互相覆盖。
	if err := taskpipeline.SetActiveTaskRef(root, sid, ctx.TaskRef); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to set active task ref: %v\n", err)
	}

	// L1 workspace 绑定（multi-task-concurrency §4）：把 cwd 锚到任务上，使本目录/
	// worktree 里的【新】窗口无需任何会话存活即可解析到它。尽力而为——绑定失败只
	// 降级为会话指针/分支解析。
	if err := worktree.BindTask(root, ctx.TaskRef, state.Branch, sid); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to bind workspace: %v\n", err)
	}

	// 非 git 项目优雅降级——门禁照常过、`complete` 照常记事实——但依赖 git 的改动面读不出，
	// 且 task 无 commit 可锚。这是 code-knowledge-base session 缺失的信号：没有它，
	// agent 在裸目录里启动 task 时不知自己在降级模式而盲目挣扎。stderr 输出保持 --json 干净。
	if !taskpipeline.IsGitRepo(root) {
		fmt.Fprintln(os.Stderr, nonGitTaskWarning())
	}

	asJSON, _ := cmd.Flags().GetBool("json")
	if asJSON {
		output, _ := json.MarshalIndent(state, "", "  ")
		fmt.Println(string(output))
		return nil
	}

	fmt.Printf("Task started: %s\n", ctx.TaskRef)
	fmt.Printf("Branch: %s\n", ctx.Branch)
	if ctx.Summary != "" {
		fmt.Printf("Summary: %s\n", ctx.Summary)
	}
	taskStartAgentsAdvisory(root)
	// 使用偏离引导（conventions-profile 会话审计，2026-08-28；均 advisory 不阻断）：
	// (a) L4 未用 worktree——主检出直接开任务分支是受支持的降级形态，但多任务并发
	//     时未提交变更共堆一处正是隔离设计要消的风险面；仅在其他未完成任务存在时
	//     提示（单任务用户零打扰）。
	// (b) L6 产物链未用——plan/goal 空白则接续字段全空（task-implement 的 plan-first
	//     advisory 在门禁才响，这里 shift-left 一行）。
	if !useWorktree {
		if others, _ := taskpipeline.ListTaskStates(root); countOtherIncomplete(others, ctx.TaskRef) > 0 {
			fmt.Fprintf(os.Stderr, "提示：当前有其他未完成任务，本任务在主检出开分支（共享工作树）——多任务并发建议 forge task start --worktree 获得独立工作树（multi-task-concurrency L4）\n")
		}
	}
	if !hasPlanInput {
		fmt.Fprintf(os.Stderr, "提示：本任务无 --plan-file/--goal——接续字段将为空（压缩/换窗口后现场靠 git 猜）；建议 task start 带 --plan-file <方案> 或 --goal <目标>，中途用 forge task decide/next 落盘（multi-task-concurrency L6）\n")
	}
	// P3 开工前产物链提示（discipline-first-gates）：预期节点未登记在 start 就说
	// （implement gate 才拦就晚了——代码已写完）。同一真相源（ArtifactChainExpectation
	// ← artifactchain.Load）；只提示不阻断、不动 implement 轮的一次性标记。
	if line := artifactStartHint(root, state); line != "" {
		fmt.Fprintf(os.Stderr, "%s\n", line)
	}
	fmt.Println()
	fmt.Println("Task gates:")
	gates := taskpipeline.DefaultGates()
	for i, g := range gates {
		auto := ""
		if g.Auto {
			auto = " [auto]"
		}
		fmt.Printf("  %d. %s (%s)%s\n", i+1, g.Name, g.ID, auto)
	}
	fmt.Println()
	fmt.Println("Run 'forge task gate <id>' to validate each gate.")

	if state.HasAcceptance() {
		fmt.Println()
		src := ""
		if planAcceptanceAdded > 0 {
			src = fmt.Sprintf(`，其中 %d 条从 --plan-file 自动提取`, planAcceptanceAdded)
		}
		fmt.Printf("验收标准（%d 条%s，forge task verify-acceptance 实跑回扣）：\n", len(state.Acceptance), src)
		for i, c := range state.Acceptance {
			exp := c.Expected
			if exp == "" {
				exp = "(退出码 0)"
			}
			fmt.Printf("  %d. %s :: %s\n", i+1, c.Run, exp)
		}
		// 预跑：把基线摆出来，失败不阻断（判据可能本来就红，先看见比做完再发现省一轮）。
		pre := RunAcceptancePreflight(root, state.Acceptance)
		printPreflightBaseline(os.Stdout, &pre)
	}

	if len(state.PlanScope) > 0 {
		fmt.Println()
		fmt.Printf("计划改动白名单（%d 条，advisory 检测 scope-drift；中途可 forge task scope add 追加）：\n", len(state.PlanScope))
		for _, s := range state.PlanScope {
			fmt.Printf("  %s\n", s)
		}
	}

	return nil
}

// validateBranchRef 确保 ref 是合法 conventional 分支名。
func validateBranchRef(ref string) error {
	validPrefixes := []string{
		"feat/", "feature/", "fix/", "bugfix/", "hotfix/",
		"refactor/", "test/", "chore/", "docs/", "ci/",
		"perf/", "build/", "style/",
	}
	for _, p := range validPrefixes {
		if strings.HasPrefix(ref, p) && len(ref) > len(p) {
			return nil
		}
	}
	return fmt.Errorf("must start with a conventional prefix (feat/, fix/, refactor/, test/, chore/, docs/, ci/, perf/, build/, style/)")
}

// isMainBranch 检查分支名是否为 main/master。
func isMainBranch(branch string) bool {
	lower := strings.ToLower(branch)
	return lower == "main" || lower == "master"
}

// createAndSwitchBranch 创建新 git 分支并切过去。
func createAndSwitchBranch(root, name string) error {
	cmd := exec.Command("git", "checkout", "-b", name)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// countOtherIncomplete counts incomplete tasks other than the given ref — the worktree
// nudge's trigger（conventions-profile 会话审计引导，2026-08-28；advisory only，单任务
// 用户零打扰）。
//
// countOtherIncomplete 数除指定 ref 外的未完成任务数——worktree 引导的触发条件
// （conventions-profile 会话审计引导，2026-08-28；仅 advisory，单任务用户零打扰）。
func countOtherIncomplete(states []*taskpipeline.TaskState, ownRef string) int {
	n := 0
	for _, s := range states {
		if s != nil && s.TaskRef != ownRef && s.CompletedAt == nil {
			n++
		}
	}
	return n
}

// emptyExpectedCount 统计「只校验退出码」的条目：期望为空且无断言。
func emptyExpectedCount(cs []tasktypes.AcceptanceCriterion) int {
	n := 0
	for _, c := range cs {
		if c.Expected == "" && len(c.Assertions) == 0 {
			n++
		}
	}
	return n
}
