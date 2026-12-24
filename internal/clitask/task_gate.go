package clitask

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/forgedata"
	"github.com/MjxUpUp/Forge/internal/projectroot"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/toolusage"
	"github.com/MjxUpUp/Forge/internal/util"
	"github.com/spf13/cobra"
)

// completeGenericTask 完成 generic 任务：领域编排在 taskpipeline.CompleteGeneric
// （2026-09 普查 A1 下沉），本包装层补 harness 提交钩子——经 CommitBestEffort
// 接缝（由 cli 注册器注入；会话语义既不属于执行器也不属于本包）。
func completeGenericTask(root string, state *taskpipeline.TaskState) error {
	if err := taskpipeline.CompleteGeneric(root, state); err != nil {
		return err
	}
	CommitBestEffort("task completed: " + state.TaskRef)
	return nil
}

// recordTreeGuardOffTree 写一条 deterministic tree-guard 记录（docs/design/task-tree-guard.md §5）：
// 错树门禁被拦下，带锚路径与当前树 id——`forge trace` 才能回答「谁在错树上推门禁」。
func recordTreeGuardOffTree(root, gateID string, state *taskpipeline.TaskState, ts taskpipeline.TreeStatus) {
	if err := checklog.Record(root, &checklog.Entry{
		Check:     checklog.CheckTreeGuard,
		Passed:    false,
		Checked:   true,
		Level:     checklog.LevelWarn,
		TaskRef:   state.TaskRef,
		SessionID: taskpipeline.CurrentSessionID(),
		Source:    checklog.EvidenceDeterministic,
		Detail:    fmt.Sprintf("tree-guard: BLOCKED（错树）gate=%s 锚=%s", gateID, ts.AnchorPath),
		Meta: map[string]string{
			"tree_guard":   "off-tree",
			"gate":         gateID,
			"anchor":       ts.AnchorPath,
			"wtid":         ts.Wtid,
			"resolve_path": "active-file-offtree",
		},
	}); err != nil {
		fmt.Fprintf(os.Stderr, "⚠ checklog 记录失败（错树判定未落盘）: %v\n", err)
	}
}

// recordTreeGuardEscape 把「关掉守护」记成 escape-hatch 行（§5）：逃生舱必须留痕，
// 否则 task-tree-guard 是静默的。逃生按既有 CheckEscapeHatch 规则计入事实清单。
// 每会话每任务至多一条（marker 节流，沿用 recordGateCmdFormEscape 的形态）。
func recordTreeGuardEscape(root string, state *taskpipeline.TaskState) {
	sid := taskpipeline.CurrentSessionID()
	marker := filepath.Join(forgedata.DataDirFor(root), "markers",
		"forge-treeguard-escape-"+util.SanitizeSessionID(sid)+"-"+util.SanitizeSessionID(state.TaskRef))
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if err := checklog.Record(root, &checklog.Entry{
		Check:     checklog.CheckEscapeHatch,
		Passed:    true,
		Checked:   true,
		Level:     checklog.LevelWarn,
		TaskRef:   state.TaskRef,
		SessionID: sid,
		Source:    checklog.EvidenceDeterministic,
		Detail:    "escape-hatch: task-tree-guard disabled (env FORGE_TASK_TREE_GUARD=0) — 错树门禁放行",
		Meta: map[string]string{
			"escape.gate":   "task-tree-guard",
			"escape.reason": checklog.EscapeReasonEnv,
			"escape.owner":  "env",
		},
	}); err != nil {
		fmt.Fprintf(os.Stderr, "⚠ checklog 记录失败（逃生舱未落盘）: %v\n", err)
	}
	_ = os.MkdirAll(filepath.Dir(marker), 0755)
	_ = util.AtomicWrite(marker, []byte("1"), 0o644)
}

func runTaskGate(cmd *cobra.Command, args []string) error {
	gateID := args[0]
	silent, _ := cmd.Flags().GetBool("silent")
	explicitRef, _ := cmd.Flags().GetString("ref")

	root, err := projectroot.Find()
	if err != nil {
		return err
	}

	var state *taskpipeline.TaskState
	if explicitRef != "" {
		state, err = taskpipeline.LoadTaskState(root, explicitRef)
		if err != nil {
			// 墙-1c（sess_cbe4047c 取证形态）：--silent 只静默"无任务"路径——
			// 显式 --ref 解析失败必须非零，否则 --ref HEAD 这类无效引用借
			// --silent 静默成功，伪造门禁推进信号。
			return fmt.Errorf("加载任务 %q 失败: %w", explicitRef, err)
		}
	} else {
		state, err = taskpipeline.ActiveTaskState(root, taskpipeline.CurrentSessionID())
		if err != nil {
			if silent {
				return nil
			}
			return fmt.Errorf("failed to load task state: %w", err)
		}
	}
	if state == nil {
		if silent {
			return nil // No task — silent exit (for hook compatibility)
		}
		return fmt.Errorf("no active task. Run 'forge task start' first")
	}

	// 校验 gate 存在
	gate := taskpipeline.GateByID(gateID)
	if gate == nil {
		return fmt.Errorf("unknown task gate: %s (valid: %s)", gateID, strings.Join(taskpipeline.GateIDs(), ", "))
	}

	// 错树守护（docs/design/task-tree-guard.md §4）：任务锚在另一棵树时，在这里过的
	// 门禁只会记在一棵空树上——三个门禁一律 BLOCK，并指名锚树与迁移动词。放行面
	// 与 guard 一致：死锚/多锚任一命中/守护关闭都不拦。
	if ts := taskpipeline.TaskTreeStatus(root, state.TaskRef); ts.State == taskpipeline.TreeOffTree {
		if taskpipeline.TreeGuardDisabled() {
			// 逃生舱留痕（§5）：关掉守护不是静默——checklog 落一条 escape-hatch，
			// 逃生随之计入完成事实；否则「错树守护」在关闭时完全没有痕迹。
			recordTreeGuardEscape(root, state)
		} else {
			recordTreeGuardOffTree(root, gateID, state, ts)
			// 用 GateBlocked 而非 fmt.Errorf：BLOCKED 契约（前缀 + 还债提示）是 agent
			// 能无歧义识别的硬失败信号，也是 compat 的 blockings 扫描面
			// （internal/compat/scan.go 认 GateBlocked 包装的位点）——否则本次新增的
			// 阻断在 compat 工件里完全不可见。
			return taskpipeline.GateBlocked("门禁 %s（错树）：任务 %s 锚在另一棵树 %s——当前目录不是该任务的 worktree，在这里过门禁只会记在一棵空树上。到锚树里跑：cd %q；或把任务迁到当前树（旧 forge worktree use 已随 core-only 移除；关闭守护：FORGE_TASK_TREE_GUARD=0，记 checklog 且任务评分 capped）",
				gateID, state.TaskRef, ts.AnchorPath, ts.AnchorPath)
		}
	}

	result, err := taskpipeline.ExecuteTaskGate(root, gateID, state)
	if err != nil {
		return err
	}

	// task-complete 的验收前置与 `task complete` 同口径（review-ruthless-3 P2-1）：
	// 零验收标准、验收从未实跑、或实跑记录已过期，都必须在 gate 这一步拒，
	// 不能拖到最后 complete 才报。放在 executor 之后，让依赖/上游未交付这类
	// 更根本的阻断先说话（它们决定任务能否交付，而不是考卷是否合格）。
	// executor 层不做这条：单测构造合成 state 会被误伤。
	if result.Passed && gateID == taskpipeline.GateComplete {
		if err := taskpipeline.CheckCompleteAcceptancePrereqs(root, state); err != nil {
			return err
		}
		// 先失败证明同理，与 `task complete` 同口径：红记录无效、没有转绿等问题要在
		// 门禁这一步就报出来。用只检查的版本——门禁可能被反复运行，不能每次都写审计记录
		// （被豁免记录的审计由 `task complete` 写）。
		if err := CheckRedFirstReadOnly(root, state); err != nil {
			return err
		}
		// 「已登记」的检查同理，顺序与 `task complete` 一致（先声明、后红记录）：改了源码
		// 却没有登记任何红判据的任务，此前能通过门禁，到最后一条命令才被拒。这项检查只读
		// 任务状态和文件列表，没有副作用。
		changed, cerr := taskpipeline.TaskChangedFilesStrict(root, state)
		if cerr != nil {
			return fmt.Errorf("红先绿已声明检查无法进行：%w。恢复路径：确认 git 可用且仓库完整（git status）后重试", cerr)
		}
		if err := CheckRedFirstDeclared(state, changed); err != nil {
			return err
		}
	}

	// Token 成本熔断（advisory）：task 累计估算 token 超阈值则警示。让 token 计量不止于
	// forge trace 可观测，而是 task gate 推进时的成本上限信号（loop engineering 成本治理）。
	if w, _ := toolusage.TaskTokenBreaker(root, state.TaskRef); w != "" {
		fmt.Fprintf(os.Stderr, "⚠️ [breaker] %s\n", w)
	}

	// Assignment advisory (P2 of the 2026-08-18 脱节修复): gating a task that is offered to
	// ANOTHER agent and never claimed is the pipeline/assignment drift precursor — warn but
	// never block (orchestrator proxying is legitimate).
	//
	// 分派 advisory（2026-08-18 脱节修复的 P2）：给「分派给另一个 agent 且从未认领」的任务
	// 过门禁正是管线/分派脱节的前兆——提醒但绝不阻断（编排器代跑合法）。
	adviseUnclaimedAssignment(root, gateID, result.Passed, state)

	// 节点租约 advisory（sync-convergence.md §4）：给他机持有活跃租约的任务过门禁
	// 是双机互踩的前兆——提醒但绝不阻断（TTL 租约管 UX 不管正确性）。
	if ls := taskpipeline.LeaseStatusForCurrentNode(state); ls.ForeignActive {
		fmt.Fprintf(os.Stderr, "⚠️ [lease] %s\n", ls.Message)
	}

	// 刻意不在此处 MarkComplete（dogfood 2026-08-18 死锁修复）：曾经「最后一道 gate 通过
	// 即 MarkComplete」，而 ActiveTaskState 对 CompletedAt!=nil 返回 nil —— 紧随其后的
	// `forge task complete` acceptance pre-flight 恰要求快照新鲜（时为 AcceptedHeadCommit==HEAD；
	// 2026-08-25 起为任务 HeadCommit 锚定的源码内容指纹，见 acceptance.go），
	// 刷新只能由 verify-acceptance（默认认 active task，可用 --ref 显式指定）完成。门一过
	// 任务即失活 → 验收刷新死锁（本次 v2 任务实测踩中：review 修复 commit 移动 HEAD 后
	// complete 永久 BLOCKED，且无任何 CLI 路径可复活）。完成 = `forge task complete` 的
	// 整个动作（pre-flight → MarkComplete → 采集完成事实 → 反馈 → 清 ref）；门禁全过只是它的
	// 前置条件，不是完成本身。
	//
	// 锁内门禁结果写入：runTaskGate 顶部的 load 早于可能长达分钟级的 ExecuteTaskGate
	// 执行——保存那个陈旧快照会静默回滚期间落盘的并发 session-link/盖章/决策写入
	//（§13 丢失更新；写入路径必须合并进锁内状态）。
	if err := taskpipeline.MutateTaskState(root, state.TaskRef, func(s *taskpipeline.TaskState) error {
		// GetHeadCommit（短 hash）是记录 head 的单一真相源——归因与 doc-gate 对
		// History head 做精确字符串比较。
		// silent（hook 路径）的结果带 Silent 标记：循环判词的 gate-repeat-blocked 只数
		// agent 主动跑门禁的 BLOCKED（loop 契约 B1-2）。
		s.RecordGateResultFrom(gateID, result.Passed, taskpipeline.GetHeadCommit(root), silent)
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save task state: %w", err)
	}

	if !silent {
		// C.3 镜像判定一次算清（BLOCKED 行与 next 行共用——next 行镜像依据设计 B 风险节
		// 「next 行被 | tail 截掉——与 C 的 stderr 兜底同批解决」）。
		mirror := mirrorBlockedToStderr(result.Passed, silent, stdoutIsTerminal())
		if result.Passed {
			fmt.Printf("  ✅ %s — passed\n", gate.Name)
		} else {
			fmt.Print(blockedResultLine(gate.Name, result.Message))
			// stderr 兜底（设计 C.3）：stdout 接管道时（`| tail/head/grep` 截断是两机审计
			// 实测主形态），BLOCKED 详情行同时写 stderr——退出码契约的文本面不再能被管道
			// 吞掉。真终端不镜像（避免双写噪音）；只镜像 BLOCKED 出口——passed 路径退出码 0
			// 已是完整契约。
			if mirror {
				fmt.Fprint(os.Stderr, blockedResultLine(gate.Name, result.Message))
			}
		}
		// 设计 B（docs/design/harness-fixes-a-g-2026-09.md）：门禁输出是唯一被确定性阅读的
		// 界面（gate 拦截后 100% 重跑），next 行挂在此处把「问下一步」变成「读门禁输出时顺手
		// 看到」；NextHint 同时落 checklog next-hint 行（B1 采纳率 = 建议命令 10 分钟内被执行）。
		// BLOCKED 后同样给出（过/拦两种出口的下一步都明确）；状态在 MutateTaskState 之后取，
		// 反映刚写入的盖章。
		// LoadTaskState(root, state.TaskRef) 重载刚盖章的那个任务——ActiveTaskState 按
		// CurrentSessionID 解析，gate --ref 指向非本会话活跃任务时会取错对象（评审）。
		st, stErr := taskpipeline.LoadTaskState(root, state.TaskRef)
		if stErr != nil {
			fmt.Fprintf(os.Stderr, "[forge] warning: next-hint skipped (task state unreadable): %v\n", stErr)
		} else {
			hint := taskpipeline.NextHint(root, st)
			fmt.Print(nextHintLine(hint.Next, hint.Reason))
			// next 行同镜像（设计 B 风险节：「next 行被 | tail 截掉——与 C 的 stderr 兜底
			// 同批解决」）：BLOCKED 出口的恢复路径必须和拦截原因一样可见。
			if mirror {
				fmt.Fprint(os.Stderr, nextHintLine(hint.Next, hint.Reason))
			}
		}
	}

	if !result.Passed {
		return fmt.Errorf("task gate %s failed", gateID)
	}

	return nil
}

// registerConventionsDefaults 落盘 conventions 兜底考卷（oracle-pipeline L1）：
// ConventionsDefaultAcceptance 算出候选，RegisterAcceptance 在 per-task 锁内合并
// （tier=conventions；锁内拒绝已完成任务的补登）。成功登记后同步推进调用方的
// 内存副本（state.Acceptance），使后续 VerifyAcceptanceWithVerdicts 实跑刚登记的套件；返回
// 实际新增的条目与「零新增的原因」（调用方据此给出口文案，不臆测档案状态——
// 复审残留②）。
func registerConventionsDefaults(root string, state *taskpipeline.TaskState) ([]taskpipeline.AcceptanceCriterion, string) {
	defaults, perr := taskpipeline.ConventionsDefaultAcceptance(root)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "⚠ conventions 档案读取失败（不兜底，零验收状态保持）：%v——修复：按 conventions 模板手工重建档案（conventions 命令已随 core-only 移除）\n", perr)
		return nil, "档案存在但读取失败（见上方 stderr——按模板手工重建；forge conventions init 已随 core-only 移除）"
	}
	if len(defaults) == 0 {
		return nil, "无 conventions 档案（按 conventions 模板手工建立；forge conventions init 已随 core-only 移除）"
	}
	added, err := taskpipeline.RegisterAcceptance(root, state.TaskRef, defaults, taskpipeline.AcceptanceSourceConventions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠ conventions 兜底登记失败：%v（保持零验收状态）\n", err)
		return nil, "登记失败（见上方 stderr）"
	}
	if len(added) == 0 {
		return nil, "档案命令均已登记（按 Run 去重）"
	}
	state.Acceptance = taskpipeline.MergeAcceptance(state.Acceptance, added)
	fmt.Printf("未登记验收标准——已从 conventions 档案自动登记默认套件（考卷层级 conventions，项目默认考卷）：\n")
	for i, c := range added {
		fmt.Printf("  [%d] %s\n", i+1, c.Run)
	}
	// 墙-2b（heldout 自动入卷）：池非空时兜底路径再抽 1 套业务坏天气集并入
	// 保留集——用户出题一次、所有任务被动受益（正确性保值管道的原意）。池空时
	// 提示沉淀（用户面的种子提醒，不打扰 agent 主流程）。
	if sets := taskpipeline.ListHeldoutSets(root, ""); len(sets) > 0 {
		if drawn, derr := taskpipeline.DrawHeldoutSets(root, "", 1); derr == nil && len(drawn) > 0 {
			if state.CompletedAt == nil {
				if total, aerr := taskpipeline.ApplyHeldoutToTask(root, state.TaskRef, drawn); aerr == nil {
					fmt.Printf("held-out 池自动入卷：并入 %s（tag=%q，共 %d 条保留题）——verify-acceptance 将实跑双套件记 gap\n", drawn[0].Name, drawn[0].Tag, total)
				} else {
					fmt.Fprintf(os.Stderr, "⚠ held-out 池自动入卷失败：%v\n", aerr)
				}
			}
		}
	} else {
		fmt.Println("ℹ held-out 池为空——业务坏天气集（金额边界/并发/退款链）可沉淀一次全程受益：forge task heldout-pool --add <file> --name <名>")
	}
	return added, ""
}

// runTaskVerifyAcceptance 实跑任务登记的每条验收标准（task start --accept），按
// 「退出码 0 + Expected 子串」判定，回填 Passed/Output 到 TaskState 并记一条
// checklog:acceptance（deterministic——forge 自己跑命令看结果，不可伪造）。这是把
// dev-workflow Plan 的"Run: <cmd>, Expected: <out>"变成不可伪造实跑证据的入口，
// 对冲 agent 自述「满足验收」却没真跑的盲区（spec-as-gate）。失败不阻塞会话，仅返回 error
// 让调用方/脚本感知退出码；Passed 字段如实落盘 + checklog，forge trace 可见。
func runTaskVerifyAcceptance(cmd *cobra.Command, args []string) error {
	root, err := projectroot.Find()
	if err != nil {
		return err
	}
	trustForeign, _ := cmd.Flags().GetBool(`trust-foreign`)
	explicitRef, _ := cmd.Flags().GetString("ref")
	return runTaskVerifyAcceptanceAt(root, explicitRef, trustForeign)
}

// stdinIsHumanTerminal 报告 stdin 是否挂在真人终端（char device）上——--trust-foreign 受信门
// 用来阻止 LLM agent（其 Bash 生成的 stdin 是管道）照拒绝文案自己的指引自我受信外来验收
// 命令的判别器。用变量（非函数）以便测试注入两侧。
//
// 已知局限（2026-08-16 复审）：mintty（Git Bash 默认终端）给原生进程的 stdin 是命名管道而非
// char device，真人在该终端下同样会被拒。刻意不提供就地逃生舱——任何 env/flag 旁路被注入的
// agent 同样设得了，等于重新打开本门要堵的自我受信洞。拒绝信息会探测 TERM_PROGRAM=mintty
// 并指引用户改用 ConPTY 终端（Windows Terminal / PowerShell）重跑。
var stdinIsHumanTerminal = func() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

// stdoutIsTerminal 报告 stdout 是否挂在终端（char device）上——C.3 stderr 兜底的判定器
// （docs/design/harness-fixes-a-g-2026-09.md）：agent 的 Bash 普遍以管道接收 stdout
// （`forge task gate … | tail -N` 是两机审计实测的最常见形态，甲机 C2 95.7%），BLOCKED
// 详情行可能被截断管道吞掉。真终端形态由 mirrorBlockedToStderr 纯函数单测覆盖，
// 本判定器只负责子进程内探测 char device。局限同源：mintty 下真人的 stdout 也是
// 管道——误判方向只是多镜像一次 stderr，无害。
var stdoutIsTerminal = func() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

// mirrorBlockedToStderr 是 C.3 的镜像判定（纯函数锚点）：仅 BLOCKED 出口 + 非 silent +
// stdout 非 TTY 时镜像到 stderr。真终端不镜像（防双写噪音）、passed 路径不镜像（退出码
// 0 已是完整契约）、silent 不镜像（hook 退出码契约不带文本面）。
func mirrorBlockedToStderr(passed, silent, stdoutTTY bool) bool {
	return !passed && !silent && !stdoutTTY
}

// blockedResultLine 与 nextHintLine 是 gate 结果行/next 行的单一格式化真相源——stdout
// 与 stderr 镜像两侧共用，防止两处格式漂移（C.3 的纯函数锚点）。
func blockedResultLine(gateName, message string) string {
	return fmt.Sprintf("  ❌ %s — BLOCKED: %s\n", gateName, message)
}

func nextHintLine(next, reason string) string {
	return fmt.Sprintf("  → next: %s（%s）\n", next, reason)
}

// runTaskVerifyAcceptanceAt 是 runTaskVerifyAcceptance 的 root 注入核心，独立出来便于
// 在临时项目上单测（不经 findProjectRoot / cobra）。实跑任务登记的每条验收标准
// （task start --accept），按「退出码 0 + Expected 子串」判定，回填 Passed/Output 到
// TaskState 并记一条 checklog:acceptance（deterministic——forge 自己跑命令看结果，不可伪造）。
// 这是把 dev-workflow Plan 的"Run: <cmd>, Expected: <out>"变成不可伪造实跑证据的入口，
// 对冲 agent 自述「满足验收」却没真跑的盲区（spec-as-gate）。explicitRef 直接指定任务
// （门禁族 --ref 一致性）；空串保持旧的活跃任务检测。
func runTaskVerifyAcceptanceAt(root, explicitRef string, trustForeign bool) error {
	var state *taskpipeline.TaskState
	var err error
	if explicitRef != "" {
		state, err = taskpipeline.LoadTaskState(root, explicitRef)
		if err != nil {
			return fmt.Errorf("加载任务 %q 失败: %w", explicitRef, err)
		}
	} else {
		state, err = taskpipeline.ActiveTaskState(root, taskpipeline.CurrentSessionID())
		if err != nil {
			return fmt.Errorf("failed to load task state: %w", err)
		}
	}
	if state == nil {
		return fmt.Errorf("no active task. Run 'forge task start' first（或用 --ref 指定任务）")
	}
	if !state.HasAcceptance() {
		// 考卷兜底（oracle-pipeline L1）：零登记时从 conventions 档案自动登记默认套件
		// （build/test/lint，tier=conventions）——项目的默认考卷而非实现者自选；兜底
		// 未成时按原因给出口（复审残留②：把「登记失败」说成「无档案可建」会引去重建
		// 无辜档案）。
		added, zeroReason := registerConventionsDefaults(root, state)
		if len(added) == 0 {
			fmt.Printf("本任务未登记验收标准（forge task start --accept \"run :: expected\" 或 forge task accept 补登）；conventions 兜底未成：%s。\n", zeroReason)
			return nil
		}
	}

	// 外来验收受信门：经 task import 或 .forge migrate 进入本 TaskState 的 Run 命令是攻击者可
	// 书写的可执行字符串（clone 恶意仓库 / 敌意 bundle）。verify-acceptance 以完整环境执行它们
	// ——未审阅就跑外来命令等于被本工具自己的 BLOCKED 指引导向的任意命令执行。故首次执行要求
	// 显式的、基于审阅的受信：无 --trust-foreign 时打印命令清单供人工审阅并拒绝（标记已在盘上，
	// 未受信的拒绝天然持久——该分支无须落盘）；带 flag 则在 per-task 锁内一次性清除标记（之后
	// 的重跑是本机验证证据，非外来载荷）。
	//
	// --trust-foreign 额外要求真人终端（stdin 是 char device）：本修复的威胁模型正是恶意内容
	// 操纵 LLM agent，而被注入的 agent 大可直接照拒绝文案的指引加上 flag——char device 检查是
	// 区分人类 shell 与 agent 管道 stdin 的唯一判别器。
	if state.AcceptanceForeign && !trustForeign {
		fmt.Println("⚠ 本任务的验收命令来自外来源（task import / 旧 .forge 数据迁移），未审阅前拒绝执行。命令清单：")
		for i, c := range state.Acceptance {
			fmt.Printf("  [%d] %s\n", i+1, c.Run)
		}
		fmt.Println("人工审阅以上命令后，在真人终端中加 --trust-foreign 重新执行；确认无害前不要受信。")
		return taskpipeline.BlockedErrorf("acceptance commands are foreign-marked; review them then re-run with --trust-foreign in a human terminal")
	}
	trusted := state.AcceptanceForeign && trustForeign
	if trusted && !stdinIsHumanTerminal() {
		// mintty（Git Bash 默认终端）给原生进程的 stdin 是命名管道而非 char device——真人
		// 在此同样被拒，且不提供就地逃生舱：agent 也能设置的 env/flag 旁路会重新打开本门
		// 要堵的自我受信洞。可行动路径是换 ConPTY 终端。
		if os.Getenv(`TERM_PROGRAM`) == `mintty` {
			return taskpipeline.BlockedErrorf("--trust-foreign 须真人在终端运行：Git Bash/mintty 的 stdin 是命名管道（非 char device），无法与 agent 管道区分——请改用 Windows Terminal / PowerShell 等 ConPTY 终端执行本命令")
		}
		return taskpipeline.BlockedErrorf("--trust-foreign 是人工审阅决策：须由真人在终端中运行（当前 stdin 非终端——agent/管道环境不得自我受信外来命令）")
	}
	// 注意：外来标记改为实跑之后、随下方结果合并一并清除——先清后跑会让跑到一半崩溃的下次
	// 尝试在无受信的情况下执行已去标记的外来命令；改为 fail-closed（崩溃后标记仍在，重跑
	// 重新要求 --trust-foreign）。

	accStart := time.Now()
	verdicts := taskpipeline.VerifyAcceptanceWithVerdicts(root, state)
	allPassed := state.AllAcceptancePassed()
	accDuration := time.Since(accStart)

	// 逐断言证据行（spec-as-gate v2，leverage-points-landing.md L2 P1）：每条断言一行
	// deterministic acceptance-assert，trace 不展开也能定位挂的是哪条断言；聚合行紧随
	// 其后保留（兼容既有强度评级与 golden）。
	for _, v := range verdicts {
		word := `FAIL`
		if v.Passed {
			word = `PASS`
		}
		spec := v.Assertion.Type
		if v.Assertion.Arg != "" {
			spec += ":" + v.Assertion.Arg
		}
		detail := fmt.Sprintf("%s — 验收 #%d 断言 %s（expected=%q）", word, v.CriterionIdx+1, spec, v.Assertion.Expected)
		if recErr := checklog.Record(root, &checklog.Entry{
			Check:   taskpipeline.CheckNameAcceptanceAssert,
			Passed:  v.Passed,
			Checked: true,
			TaskRef: state.TaskRef,
			Detail:  detail,
		}); recErr != nil {
			fmt.Fprintf(os.Stderr, "⚠ checklog 记录失败（断言证据未落盘）: %v\n", recErr)
		}
	}

	if recErr := checklog.Record(root, &checklog.Entry{
		Check:   taskpipeline.CheckNameAcceptance,
		Passed:  allPassed,
		Checked: true,
		TaskRef: state.TaskRef,
		Detail:  formatAcceptanceDetail(state.Acceptance),
		// 轨迹：耗时与判据条数（steps）同批落章——report 的「轨迹」行直接读，
		// 不再拿墙钟差猜「验收花了多久」。
		DurationMS: accDuration.Milliseconds(),
		Steps:      len(state.Acceptance),
		// 通过条数/总条数进 Meta：循环判词的 no-progress 规则读结构化键，不解析 Detail 散文。
		Meta: map[string]string{
			taskpipeline.MetaKeyAcceptancePassed: strconv.Itoa(acceptancePassCount(state.Acceptance)),
			taskpipeline.MetaKeyAcceptanceTotal:  strconv.Itoa(len(state.Acceptance)),
		},
	}); recErr != nil {
		fmt.Fprintf(os.Stderr, "⚠ checklog 记录失败（验收证据未落盘）: %v\n", recErr)
	}

	// held-out 双套件（focus-batches §2a）：登记了保留集的任务，可见套件跑完后实跑
	// held-out 并记 gap 行（可见全过而保留集挂 = test-generalization gap，SpecBench
	// 形态）。未登记时 VerifyHeldout 是 no-op（Checked=false）。
	if held := taskpipeline.VerifyHeldout(root, state); held.Checked {
		if held.VisiblePassed && !held.HeldoutPassed {
			fmt.Fprintf(os.Stderr, "⚠ held-out gap：可见验收全过但保留集挂 %d 条（cheat-suspect——修真实行为而非保留集）\n", len(held.FailedHeldout))
		} else if !held.HeldoutPassed {
			fmt.Fprintf(os.Stderr, "⚠ held-out 挂 %d 条（可见套件也未全过，acceptance gate 主阻断）\n", len(held.FailedHeldout))
		}
	}

	// 在 per-task 锁内把验收「结果」合并到最新盘上状态（设计§13）：裸 SaveTaskState 回写实跑前
	// 快照会覆盖并发 resume/decide 的接续写入——丢的恰是 import 要保的数据。MutateTaskState
	// 锁内重载；结果按 (Run, Expected) 二元组匹配到最新 acceptance spec 上，并发改过的 spec
	// 不会被盖上另一条命令的结果；外来标记（受信分支）也在此翻——实跑之后、fail-closed（见上 NOTE）。
	// 同因复发（loop 契约 B1-1）在合并后的权威状态上判定，并把自动死路记录写在同一
	// 把锁内；复发本身只出 advisory 行，不改退出码契约。
	var recurrences []taskpipeline.AcceptanceRecurrence
	loopCfg := taskpipeline.LoadLoopConfig(root)
	if err := taskpipeline.MutateTaskState(root, state.TaskRef, func(s *taskpipeline.TaskState) error {
		taskpipeline.MergeAcceptanceResults(s, state.Acceptance, trusted)
		recurrences = taskpipeline.DetectAcceptanceRecurrences(loopCfg, s.Acceptance)
		taskpipeline.RecordRecurrenceDeadEnds(s, recurrences)
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save acceptance results: %w", err)
	}
	if trusted {
		fmt.Println("已受信外来验收命令（--trust-foreign）——验收实跑完成、外来标记已清除，后续重跑按本机证据处理。")
	}
	for _, r := range recurrences {
		fmt.Printf("ADVISORY: 验收 #%d 改动后同因失败 ×%d（指纹 %s）——本轮应停止并升级人工（%s）；已自动记为已证伪方案\n",
			r.CriterionIdx+1, r.Count, r.Fingerprint, loopResetHint)
		if recErr := checklog.Record(root, &checklog.Entry{
			Check:   checklog.CheckAcceptanceRecurrence,
			Passed:  false,
			Checked: true,
			Level:   checklog.LevelAdvisory,
			TaskRef: state.TaskRef,
			Detail:  fmt.Sprintf("ADVISORY: 验收 #%d（%s）改动后同因失败 ×%d", r.CriterionIdx+1, r.Run, r.Count),
			Meta: map[string]string{
				"criterion":     strconv.Itoa(r.CriterionIdx + 1),
				"fingerprint":   r.Fingerprint,
				"change_hashes": strings.Join(r.ChangeHashes, ","),
				"note":          r.Note,
			},
		}); recErr != nil {
			fmt.Fprintf(os.Stderr, "⚠ checklog 记录失败（复发行未落盘）: %v\n", recErr)
		}
	}

	fmt.Println("验收标准实跑结果：")
	for i, c := range state.Acceptance {
		mark := "✅"
		if !c.Passed {
			mark = "❌"
		}
		exp := c.Expected
		if exp == "" {
			exp = "(退出码 0)"
		}
		fmt.Printf("  %s [%d] %s :: %s\n", mark, i+1, c.Run, exp)
		for _, v := range verdicts {
			if v.CriterionIdx != i {
				continue
			}
			vMark := "✅"
			if !v.Passed {
				vMark = "❌"
			}
			spec := v.Assertion.Type
			if v.Assertion.Arg != "" {
				spec += ":" + v.Assertion.Arg
			}
			fmt.Printf("     %s assert %s :: %s\n", vMark, spec, v.Assertion.Expected)
		}
		if !c.Passed && c.Output != "" {
			for _, line := range splitLines(c.Output) {
				fmt.Printf("     %s\n", line)
			}
		}
	}
	fmt.Println(strings.Repeat("─", 40))
	// 需求覆盖表（reqtrace.go，提案 W3.2）：只对采用了需求 ID 的任务输出。
	if cov := taskpipeline.TaskRequirementCoverage(root, state); cov.HasTraceData() {
		fmt.Println(taskpipeline.FormatRequirementCoverage(cov))
	}
	if allPassed {
		fmt.Printf("✅ 全部通过 — 真实结果已记为 deterministic 证据（checklog: %s）\n", taskpipeline.CheckNameAcceptance)
		printLoopVerdictLine(root, state.TaskRef)
		return nil
	}
	fmt.Printf("❌ 存在未通过项 — 失败结果已记入 checklog（%s）\n", taskpipeline.CheckNameAcceptance)
	printLoopVerdictLine(root, state.TaskRef)
	return fmt.Errorf("acceptance verification failed")
}

// loopResetHint is the human exit named by recurrence advisories.
//
// loopResetHint 是复发 advisory 里指明的人工出口。
const loopResetHint = `forge task finding --reset-loop --note "<新方向>"`

// printLoopVerdictLine prints the loop verdict as the last line of
// verify-acceptance (loop-contract B1-2) from the freshly merged on-disk state,
// so an outer loop reads it right after the verification it just ran.
//
// printLoopVerdictLine 在 verify-acceptance 末行打印循环判词（loop 契约 B1-2），
// 按刚合并落盘的状态计算——外层循环验证完立刻能读到。
func printLoopVerdictLine(root, ref string) {
	merged, err := taskpipeline.LoadTaskState(root, ref)
	if err != nil {
		return
	}
	fmt.Println(taskpipeline.FormatLoopVerdictLine(taskpipeline.ComputeLoopVerdict(root, merged)))
}

// acceptancePassCount counts Passed criteria (the Meta value of the aggregate row).
//
// acceptancePassCount 数 Passed 的验收条数（聚合行 Meta 的值）。
func acceptancePassCount(cs []taskpipeline.AcceptanceCriterion) int {
	n := 0
	for _, c := range cs {
		if c.Passed {
			n++
		}
	}
	return n
}

// formatAcceptanceDetail 生成 checklog:acceptance 的 Detail 摘要——「PASS/FAIL — k/n 通过」，
// 让 forge trace 不展开每条也能一眼看出验收整体结果。
func formatAcceptanceDetail(cs []taskpipeline.AcceptanceCriterion) string {
	passed := 0
	for _, c := range cs {
		if c.Passed {
			passed++
		}
	}
	word := `FAIL`
	if passed == len(cs) {
		word = `PASS`
	}
	return fmt.Sprintf("%s — %d/%d 验收标准通过", word, passed, len(cs))
}

// splitLines splits s into non-empty lines, normalizing CRLF. Sister of
// internal/cli/verify.go splitLines (test helpers can't be shared across packages).
//
// splitLines 把 s 按行切分并去空行（归一 CRLF）。与 internal/cli/verify.go 的
// 同名助手同实现（无法跨包共享，注释互指防漂移）。
func splitLines(s string) []string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	return slices.DeleteFunc(lines, func(l string) bool { return l == "" })
}
