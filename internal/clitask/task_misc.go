package clitask

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/MjxUpUp/Forge/internal/projectroot"
	"github.com/MjxUpUp/Forge/internal/taskcontext"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/spf13/cobra"
)

// resolveTaskState 解析目标任务：--ref 显式指定优先，否则取 session 绑定的活跃
// 任务。错误策略沿主流形态：显式 ref 失败原样透传、活跃态失败包英文上下文。
// （2026-09 普查 P3-4：14 处序言实测仅少数纯同构——错误文案/nil 兜底/silent
// 各异属刻意 UX；语义完全一致的 raw-err 族共 3 处全部收敛——本文件 2 处 +
// task_impact 1 处，其余分化形态保留原地。）
func resolveTaskState(root, explicitRef string) (*taskpipeline.TaskState, error) {
	if explicitRef != "" {
		return taskpipeline.LoadTaskState(root, explicitRef)
	}
	state, err := taskpipeline.ActiveTaskState(root, taskpipeline.CurrentSessionID())
	if err != nil {
		return nil, fmt.Errorf("failed to load task state: %w", err)
	}
	return state, nil
}

func runTaskStatus(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")
	explicitRef, _ := cmd.Flags().GetString("ref")

	root, err := projectroot.Find()
	if err != nil {
		return err
	}

	state, err := resolveTaskState(root, explicitRef)
	if err != nil {
		return err
	}
	if state == nil {
		if asJSON {
			// --json 契约：stdout 只放机器可解析内容——空场景的人类提示行同样会
			// 弄坏 jq 类消费者。
			fmt.Println(`{"task_ref": null, "active": false, "hint": "forge task start"}`)
			return nil
		}
		fmt.Println("No active task (not on a feature branch or no task started).")
		fmt.Println("Run 'forge task start' to begin a task.")
		return nil
	}

	if asJSON {
		// loop 契约 B1-2：在整个 TaskState 之外追加顶层 loop_verdict。嵌入结构体而不是
		// 先编码成 map 再加键——map 会把原有键按字母重排，嵌入保持原顺序、新键在末尾。
		// ComputeLoopVerdict 只读（不写盘、不落审计行）。
		out := struct {
			*taskpipeline.TaskState
			LoopVerdict taskpipeline.LoopVerdict `json:"loop_verdict"`
		}{state, taskpipeline.ComputeLoopVerdict(root, state)}
		output, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(output))
		return nil
	}

	fmt.Printf("Task: %s\n", state.TaskRef)
	fmt.Printf("Branch: %s\n", state.Branch)
	if state.Summary != "" {
		fmt.Printf("Summary: %s\n", state.Summary)
	}
	// 多仓 workspace 上下文（Step 4）：单行 fail-open——清单是全局 store，
	// 任何故障静默省略该行。
	if line := workspaceContextLine(root, state.CrossRepoImpact); line != "" {
		fmt.Println(line)
	}
	// 错树守护的状态面（docs/design/task-tree-guard.md §4）：锚在别处时一行说清，免得
	// 门禁 BLOCK 之后还得去翻 workspaces/<wtid>.json 才知道锚在哪。
	if ts := taskpipeline.TaskTreeStatus(root, state.TaskRef); ts.State == taskpipeline.TreeOffTree {
		fmt.Printf("Tree: off-tree（锚：%s——当前目录不是该任务的 worktree；cd 过去——worktree 命令已随 core-only 移除）\n", ts.AnchorPath)
	} else if ts.State == taskpipeline.TreeDeadAnchor {
		fmt.Printf("Tree: dead-anchor（锚：%s 已不存在——worktree janitor 已随 core-only 移除，手工删掉该任务状态即可）\n", ts.AnchorPath)
	}
	fmt.Printf("Started: %s\n", state.StartedAt.Format("2006-01-02 15:04"))
	fmt.Println(strings.Repeat("─", 40))

	gates := taskpipeline.DefaultGates()
	for _, g := range gates {
		marker := "  "
		status := "pending"

		for _, r := range state.History {
			if r.Gate == g.ID {
				if r.Passed {
					marker = "✅"
					status = "passed"
				} else {
					marker = "❌"
					status = "failed"
				}
			}
		}

		if state.CurrentGate == g.ID {
			marker = "🚦"
			status = "current"
		}

		fmt.Printf("%s %-18s %s\n", marker, g.Name, status)
	}

	fmt.Println(strings.Repeat("─", 40))
	// 设计 B：status 与 gate/complete 同款 next 行——agent 读状态时顺手看到恰好一条下一步。
	hint := taskpipeline.NextHint(root, state)
	fmt.Printf("→ next: %s（%s）\n", hint.Next, hint.Reason)
	fmt.Println(strings.Repeat("─", 40))

	if state.HasAcceptance() {
		fmt.Println("验收标准:")
		for i, c := range state.Acceptance {
			mark := "⏳"
			status := "未验证"
			if c.Passed {
				mark = "✅"
				status = "通过"
			} else if c.Output != "" {
				// Output 仅在 verify-acceptance 实跑后回填——区分「没跑过」(⏳)与「跑过且失败」(❌)。
				mark = "❌"
				status = "失败"
			}
			exp := c.Expected
			if exp == "" {
				exp = "(退出码 0)"
			}
			fmt.Printf("  %s [%d] %s :: %s — %s\n", mark, i+1, c.Run, exp, status)
		}
		fmt.Println(strings.Repeat("─", 40))
	}

	if len(state.SpecArtifacts) > 0 {
		fmt.Printf("产物链（L6 契约层，%d 个已登记）：\n", len(state.SpecArtifacts))
		names := make([]string, 0, len(state.SpecArtifacts))
		for name := range state.SpecArtifacts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			ref := state.SpecArtifacts[name]
			line := fmt.Sprintf("  %s → %s (%s)", name, ref.Path, ref.Hash)
			if taskpipeline.ArtifactCurrentHash(root, ref) != ref.Hash {
				line += " ⚠️漂移（重登记: forge task start --change 或重新钉产物）"
			}
			if apr, has := state.ArtifactApprovals[name]; has {
				line += fmt.Sprintf(" [已审批 by %s]", apr.By)
			}
			fmt.Println(line)
		}
		fmt.Println(strings.Repeat("─", 40))
	}

	// 回环状态（artifact-chain-workflow.md「回边语义」节）：耗尽即升级人工——
	// 这行是给 agent 与人看的显式路标。
	if state.LoopExhausted != nil {
		fmt.Printf("回环耗尽（%s）: %s —— 升级人工：forge task finding --reset-loop --note \"<裁决>\"\n",
			state.LoopExhausted.Reason, state.LoopExhausted.Detail)
		fmt.Println(strings.Repeat("─", 40))
	}

	if len(state.PlanScope) > 0 {
		fmt.Printf("计划改动白名单（%d 条）：\n", len(state.PlanScope))
		for _, s := range state.PlanScope {
			fmt.Printf("  %s\n", s)
		}
		fmt.Println(strings.Repeat("─", 40))
	}

	if state.CompletedAt != nil {
		fmt.Printf("Completed: %s\n", state.CompletedAt.Format("2006-01-02 15:04"))
	} else if state.CurrentGate != "" {
		fmt.Printf("Next: forge task gate %s\n", state.CurrentGate)
	}

	return nil
}

// runTaskScopeAdd 把 glob 追加到当前任务的 PlanScope（去重）。支持中途迭代——规划不是
// task start 一次锁死：分层定位、「重新考虑改哪些文件」
// 都印证 scope 是演进的。持久化后立即生效（后续 hook 据此 advisory 检测 drift）。
func runTaskScopeAdd(cmd *cobra.Command, args []string) error {
	root, err := projectroot.Find()
	if err != nil {
		return err
	}
	// --ref pins the task explicitly (task 子命令族一致性：scope-drift 拦截后 agent 按惯性
	// 带 --ref 追加，旧版 unknown flag 白跑一轮）。空则保持旧的活跃任务检测。
	explicitRef, _ := cmd.Flags().GetString("ref")
	var state *taskpipeline.TaskState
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
	existing := make(map[string]bool, len(state.PlanScope))
	for _, s := range state.PlanScope {
		existing[s] = true
	}
	added := 0
	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" || existing[a] {
			continue
		}
		state.PlanScope = append(state.PlanScope, a)
		existing[a] = true
		added++
	}
	// 锁内 scope 写入——PlanScope 在锁内合并（§13 丢失更新）。
	if err := taskpipeline.MutateTaskState(root, state.TaskRef, func(s *taskpipeline.TaskState) error {
		existing := make(map[string]bool, len(s.PlanScope))
		for _, p := range s.PlanScope {
			existing[p] = true
		}
		for _, a := range args {
			a = strings.TrimSpace(a)
			if a == "" || existing[a] {
				continue
			}
			s.PlanScope = append(s.PlanScope, a)
			existing[a] = true
		}
		// 手工追加即接管 scope（designcheck.go ApplyDesignTouchpoints：手工声明优先）——
		// 否则方案重登记会用触点整体覆盖掉这里追加的条目。
		if len(args) > 0 {
			s.PlanScopeSource = ""
		}
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save task state: %w", err)
	}
	fmt.Printf("PlanScope 现共 %d 条（本次新增 %d）：\n", len(state.PlanScope), added)
	for _, s := range state.PlanScope {
		fmt.Printf("  %s\n", s)
	}
	return nil
}

// runTaskOverride 设置 per-task 逃生舱（方案5 防泄漏）。优先于全局 env——一个任务逃生
// 不污染同 shell 的其他任务。用了任一逃生舱会记 CheckEscapeHatch 并把 evidence Strength
// cap 到 Weak（让逃生有代价，对冲「硬门禁 + 全局逃生 = 假硬门禁」反噬）。legitimate 用途：
// doc-only 仓库、生成代码、CI；勿用于逃避 read-before-edit/test-coverage。
func runTaskOverride(cmd *cobra.Command, args []string) error {
	root, err := projectroot.Find()
	if err != nil {
		return err
	}
	explicitRef, _ := cmd.Flags().GetString("ref")
	wa, _ := cmd.Flags().GetString("work-activity")
	tc, _ := cmd.Flags().GetString("test-coverage")
	ag, _ := cmd.Flags().GetString(`acceptance-gate`)
	sd, _ := cmd.Flags().GetString("skill-decisions")

	state, err := resolveTaskState(root, explicitRef)
	if err != nil {
		return err
	}
	if state == nil {
		return fmt.Errorf("no active task. Run 'forge task start' first")
	}

	changed := false
	if wa != "" {
		if wa != "disable" {
			return fmt.Errorf("--work-activity 只接受 disable，got %q", wa)
		}
		state.Overrides.WorkActivity = "disable"
		changed = true
	}
	if tc != "" {
		if tc != "disable" {
			return fmt.Errorf("--test-coverage 只接受 disable，got %q", tc)
		}
		state.Overrides.TestCoverage = "disable"
		changed = true
	}
	if ag != "" {
		if ag != `disable` {
			return fmt.Errorf(`--acceptance-gate 只接受 disable，got %q`, ag)
		}
		state.Overrides.AcceptanceGate = `disable`
		changed = true
	}
	if sd != "" {
		if sd != "disable" {
			return fmt.Errorf(`--skill-decisions 只接受 disable，got %q`, sd)
		}
		state.Overrides.SkillDecisions = "disable"
		changed = true
	}
	dg, _ := cmd.Flags().GetString("doc-gate")
	if dg != "" {
		if dg != "disable" {
			return fmt.Errorf(`--doc-gate 只接受 disable，got %q`, dg)
		}
		state.Overrides.DocGate = "disable"
		changed = true
	}
	ac, _ := cmd.Flags().GetString("artifact-chain")
	if ac != "" {
		if ac != "disable" {
			return fmt.Errorf(`--artifact-chain 只接受 disable，got %q`, ac)
		}
		state.Overrides.ArtifactChain = "disable"
		changed = true
	}
	rf, _ := cmd.Flags().GetString("red-first")
	if rf != "" {
		if rf != "disable" {
			return fmt.Errorf(`--red-first 只接受 disable，got %q`, rf)
		}
		// 理由必填：这个豁免放行的是一条证明不了「新行为先失败过」的红记录，为什么
		// 可以放行必须写下来，供评审查看。先校验再改状态——不带理由时任务状态不变。
		reason := ""
		if r, _ := cmd.Flags().GetString("reason"); strings.TrimSpace(r) != "" {
			reason = strings.TrimSpace(r)
		}
		if reason == "" {
			return fmt.Errorf(`--red-first disable 必须同时用 --reason "<理由>" 写明原因：例如「任务在规则收紧之前开工，红记录已无法重新登记」`)
		}
		state.Overrides.RedFirst = "disable"
		state.Overrides.RedFirstReason = reason
		changed = true
	}
	gc, _ := cmd.Flags().GetString("goal-contract")
	if gc != "" {
		if gc != "disable" {
			return fmt.Errorf(`--goal-contract 只接受 disable，got %q`, gc)
		}
		if rf != "" {
			return fmt.Errorf(`--goal-contract 与 --red-first 不能同时设置：两者共用 --reason，请分两次设置`)
		}
		// 理由必填，与 --red-first 同理：豁免放行的是「改目标等于改判据」这条阻断，
		// 为什么可以放行必须写下来。先校验再改状态。
		reason := ""
		if r, _ := cmd.Flags().GetString("reason"); strings.TrimSpace(r) != "" {
			reason = strings.TrimSpace(r)
		}
		if reason == "" {
			return fmt.Errorf(`--goal-contract disable 必须同时用 --reason "<理由>" 写明原因：例如「目标在开工后经人确认修订」`)
		}
		state.Overrides.GoalContract = "disable"
		state.Overrides.GoalContractReason = reason
		changed = true
	} else if rf == "" && cmd.Flags().Changed("reason") {
		return fmt.Errorf(`--reason 只与 --red-first disable 或 --goal-contract disable 一起使用`)
	}
	if !changed {
		fmt.Printf("当前 per-task 逃生舱：%s\n", describeOverrides(state.Overrides))
		fmt.Println(`设置：--work-activity disable / --acceptance-gate disable / --red-first disable --reason "<理由>" / --goal-contract disable --reason "<理由>"（验证类逃生降证据强度到 Weak，重证据任务按证据缩放豁免；work-activity 不降）`)
		return nil
	}
	// 锁内逃生舱写入——只合并 Overrides 字段（§13 丢失更新）。
	if err := taskpipeline.MutateTaskState(root, state.TaskRef, func(s *taskpipeline.TaskState) error {
		s.Overrides = state.Overrides
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save task state: %w", err)
	}
	fmt.Printf("已设置 per-task 逃生舱：%s\n", describeOverrides(state.Overrides))
	fmt.Println("注意：验证类逃生舱（test-coverage/acceptance-gate/skill-decisions）会记 checklog 并把任务 evidence 强度 cap 到 Weak（重证据任务按 2026-08 证据缩放豁免）；work-activity 是节奏门禁，只审计不降强度。")
	return nil
}

func describeOverrides(o taskpipeline.TaskOverrides) string {
	var parts []string
	if o.WorkActivity == "disable" {
		parts = append(parts, "work-activity=disable")
	}
	if o.TestCoverage == "disable" {
		parts = append(parts, "test-coverage=disable")
	}
	if o.AcceptanceGate == `disable` {
		parts = append(parts, `acceptance-gate=disable`)
	}
	if o.SkillDecisions == "disable" {
		parts = append(parts, "skill-decisions=disable")
	}
	if o.DocGate == "disable" {
		parts = append(parts, "doc-gate=disable")
	}
	if o.ArtifactChain == "disable" {
		parts = append(parts, "artifact-chain=disable")
	}
	if o.RedFirst == "disable" {
		if r := strings.TrimSpace(o.RedFirstReason); r != "" {
			parts = append(parts, "red-first=disable（理由："+r+"）")
		} else {
			parts = append(parts, "red-first=disable")
		}
	}
	if o.GoalContract == "disable" {
		if r := strings.TrimSpace(o.GoalContractReason); r != "" {
			parts = append(parts, "goal-contract=disable（理由："+r+"）")
		} else {
			// 判定要求理由非空（taskpipeline.GoalContractOverridden）：只有标志的状态没有生效，
			// 显示不能让人以为已经豁免。命令行设不出这种状态，只有手改任务状态才会出现。
			parts = append(parts, "goal-contract=disable（缺理由，未生效）")
		}
	}
	if len(parts) == 0 {
		return "（无）"
	}
	return strings.Join(parts, ", ")
}

// runTaskScopeShow 打印声明的 PlanScope + 实时 scope-drift（实改源码 vs 声明的差集）。
// drift 全程 advisory：变更影响分析召回率仅 ~44%，scope 是 prediction 非 contract，
// 偏差是常态信号——这里只是把它从隐性变成可度量、可回顾，绝不阻塞。
func runTaskScopeShow(cmd *cobra.Command, args []string) error {
	root, err := projectroot.Find()
	if err != nil {
		return err
	}
	state, err := taskpipeline.ActiveTaskState(root, taskpipeline.CurrentSessionID())
	if err != nil {
		return fmt.Errorf("failed to load task state: %w", err)
	}
	if state == nil {
		return fmt.Errorf("no active task. Run 'forge task start' first")
	}

	fmt.Printf("Task: %s\n", state.TaskRef)
	if len(state.PlanScope) == 0 {
		fmt.Println("PlanScope: 空（未声明计划改动白名单——无声明则不检测 scope-drift）")
		fmt.Println("声明: forge task start --scope <glob>  或中途追加: forge task scope add <glob>")
		return nil
	}
	fmt.Printf("PlanScope（%d 条，声明态 / desired state）：\n", len(state.PlanScope))
	for _, s := range state.PlanScope {
		fmt.Printf("  %s\n", s)
	}
	fmt.Println(strings.Repeat("─", 40))

	changed := taskpipeline.ChangedFiles(root, state)
	drift := taskpipeline.ScopeDrift(changed, state.PlanScope)
	if len(drift) == 0 {
		fmt.Println("scope-drift: 无（实改源码均在声明内 ✅）")
		return nil
	}
	fmt.Printf("scope-drift（advisory，%d 个源码文件超出声明——实改态 vs 声明态差集）：\n", len(drift))
	for _, f := range drift {
		fmt.Printf("  ⚠ %s\n", f)
	}
	fmt.Println("(advisory：不阻塞。偏差供 review 参考，用 forge task scope add <glob> 收编)")
	return nil
}

func runTaskScore(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")
	showHistory, _ := cmd.Flags().GetBool("history")
	explicitRef, _ := cmd.Flags().GetString("ref")

	root, err := projectroot.Find()
	if err != nil {
		return err
	}

	// 显示所有已完成 task 的事实历史（2.3 起没有分数字段可列）
	if showHistory {
		states, err := taskpipeline.ListTaskStates(root)
		if err != nil {
			return err
		}
		var done []*taskpipeline.TaskState
		for _, s := range states {
			if s.CompletedAt != nil {
				done = append(done, s)
			}
		}
		if len(done) == 0 {
			fmt.Println("No completed tasks yet.")
			return nil
		}
		if asJSON {
			output, _ := json.MarshalIndent(done, "", "  ")
			fmt.Println(string(output))
			return nil
		}
		fmt.Println("Task Completion Facts:")
		fmt.Println(strings.Repeat("─", 60))
		for _, s := range done {
			ev := taskpipeline.BuildTaskEvidence(root, s)
			// 被豁免的红记录不计入红先绿的计数；写明有几条，读的人才知道它们的存在。
			excused := ""
			if ev.RedFirstExcused > 0 {
				excused = fmt.Sprintf("（另有 %d 条已豁免，不计入红先绿）", ev.RedFirstExcused)
			}
			fmt.Printf("  %s — %s  判据 %d/%d 红先绿 %d/%d%s 评审 %d 轮 逃生 %d\n",
				s.TaskRef, s.CompletedAt.Format("2006-01-02 15:04"),
				ev.CriteriaPassed, ev.Criteria, ev.RedFirstClosed, ev.RedFirstTrials, excused, ev.ReviewRounds, ev.Escapes)
		}
		return nil
	}

	// 加载单个 task
	var state *taskpipeline.TaskState
	if explicitRef != "" {
		state, err = taskpipeline.LoadTaskState(root, explicitRef)
		if err != nil {
			return err
		}
	} else {
		state, err = taskpipeline.ActiveTaskState(root, taskpipeline.CurrentSessionID())
		if err != nil {
			return fmt.Errorf("failed to load task state: %w", err)
		}
		// 兜底：完成的 task 不再 active 但仍可读完成事实。
		if state == nil {
			ctx := taskcontext.Detect(root)
			if ctx.IsSet() {
				state, _ = taskpipeline.LoadTaskState(root, ctx.TaskRef)
			}
		}
	}
	if state == nil {
		return fmt.Errorf("no active task")
	}

	if !state.IsComplete() {
		return fmt.Errorf("task not complete. Complete it first with 'forge task complete'")
	}
	// 2.3 起不补算任何合成量：完成证据只读事实清单（BuildTaskEvidence）。

	if asJSON {
		output, _ := json.MarshalIndent(taskpipeline.BuildTaskEvidence(".", state), "", "  ")
		fmt.Println(string(output))
		return nil
	}

	fmt.Printf("Task: %s\n", state.TaskRef)
	fmt.Println(strings.Repeat("─", 60))
	ev := taskpipeline.BuildTaskEvidence(".", state)
	fmt.Printf("  %-15s %3d\n", "判据", ev.Criteria)
	fmt.Printf("  %-15s %3d\n", "红先绿", ev.RedFirstClosed)
	fmt.Printf("  %-15s %3d\n", "评审轮次", ev.ReviewRounds)
	fmt.Printf("  %-15s %3d\n", "逃生舱", ev.Escapes)
	// 审查-返工循环度量（检验审查流程是否收敛的结果指标）。仅信息展示。
	if ev.ReviewRounds > 0 {
		fmt.Printf("  返工轮次: review pass %d 轮\n", ev.ReviewRounds)
	}
	return nil
}

func runTaskList(cmd *cobra.Command, args []string) error {
	if open, _ := cmd.Flags().GetBool("open"); open {
		return runTaskListOpen(cmd)
	}
	if ws, _ := cmd.Flags().GetBool("workspace"); ws {
		return fmt.Errorf("--workspace 只配合 --open 使用")
	}
	if all, _ := cmd.Flags().GetBool("all-projects"); all {
		return fmt.Errorf("--all-projects 只配合 --open 使用")
	}
	root, err := projectroot.Find()
	if err != nil {
		return err
	}

	states, err := taskpipeline.ListTaskStates(root)
	if err != nil {
		return err
	}
	if len(states) == 0 {
		fmt.Println("No tasks found.")
		return nil
	}

	asJSON, _ := cmd.Flags().GetBool("json")
	timeline, _ := cmd.Flags().GetBool("timeline")
	planConversion, _ := cmd.Flags().GetBool("plan-conversion")

	if planConversion {
		if asJSON {
			return fmt.Errorf("--plan-conversion 暂不支持 --json（报告为纯文本面）；二选一")
		}
		return runPlanConversionReport(states)
	}

	if asJSON {
		output, _ := json.MarshalIndent(states, "", "  ")
		fmt.Println(string(output))
		return nil
	}

	if timeline {
		return runTaskTimeline(root, states)
	}

	fmt.Println("Tasks:")
	fmt.Println(strings.Repeat("─", 60))
	for _, s := range states {
		status := "active"
		if s.CompletedAt != nil {
			status = "completed"
		}
		fmt.Printf("  %-25s %s\n", s.TaskRef, status)
	}
	return nil
}

// runTaskListOpen handles `task list --open`: every incomplete task in scope, for the user to pick which to resume.
//
// runTaskListOpen 处理 `task list --open`：列出范围内全部未完成任务，供用户挑选要接续哪个
// （方案 REQ-5）。只读；零任务不是错误（JSON 空数组 / 文本一行，exit 0）。与 --timeline、
// --plan-conversion 互斥。
func runTaskListOpen(cmd *cobra.Command) error {
	for _, f := range []string{"timeline", "plan-conversion"} {
		if v, _ := cmd.Flags().GetBool(f); v {
			return fmt.Errorf("--open 与 --%s 二选一", f)
		}
	}
	scope, err := scopeFromFlags(cmd)
	if err != nil {
		return err
	}
	groups, err := collectScopedTasks(scope, stderrWriter)
	if err != nil {
		return err
	}
	entries := openEntries(groups)
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		if entries == nil {
			entries = []openTaskEntry{}
		}
		out, _ := json.MarshalIndent(entries, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	if len(entries) == 0 {
		fmt.Println("没有未完成任务")
		return nil
	}
	fmt.Printf("未完成任务（%d 个）：\n", len(entries))
	for i, e := range entries {
		fmt.Println(renderOpenEntryLine(i+1, e, scope != scopeProject))
	}
	fmt.Println("→ 让用户选择要接续哪个，再运行 forge task resume --ref <ref>（其他项目的任务需先进入该项目目录；一个会话只接续一个，其余建议另开会话）")
	return nil
}

// runTaskTimeline 按 session 分组 task 并展示 ASCII timeline。
func runTaskTimeline(root string, states []*taskpipeline.TaskState) error {
	sessions, err := taskpipeline.LoadSessions(root)
	if err != nil {
		// 加载不出 session 时回退到简单 flat list。
		fmt.Println("Task Timeline (session data unavailable):")
		fmt.Println(strings.Repeat("─", 60))
		for _, s := range states {
			printTaskLine(s)
		}
		return nil
	}

	// 建 session → tasks 索引
	sessionTasks := make(map[string][]*taskpipeline.TaskState)
	var orphanTasks []*taskpipeline.TaskState

	for _, s := range states {
		if s.SessionID == "" {
			orphanTasks = append(orphanTasks, s)
		} else {
			sessionTasks[s.SessionID] = append(sessionTasks[s.SessionID], s)
		}
	}

	fmt.Println("Task Timeline:")
	fmt.Println(strings.Repeat("─", 70))

	// 按时间顺序打印 session
	for _, sess := range sessions {
		tasks, ok := sessionTasks[sess.SessionID]
		if !ok || len(tasks) == 0 {
			continue
		}

		// session 头部
		endTime := ""
		latest := findLatestTaskTime(tasks)
		if !latest.IsZero() {
			endTime = fmt.Sprintf(" - %s", latest.Format("15:04"))
		} else {
			endTime = " - ..."
		}
		agentStr := ""
		if sess.AgentType != "" {
			agentStr = fmt.Sprintf(" [%s]", sess.AgentType)
		}
		fmt.Printf("\nSession %s%s\n", sess.SessionID, agentStr)
		fmt.Printf("  %s%s\n", sess.StartedAt.Format("01-02 15:04"), endTime)

		// session 内按开始时间排序 task
		sortTasksByTime(tasks)

		for j, t := range tasks {
			prefix := "  ├──"
			if j == len(tasks)-1 {
				prefix = "  └──"
			}
			printTaskTreeLine(prefix, t)
		}
	}

	// 打印 orphan task（无 session 关联）
	if len(orphanTasks) > 0 {
		fmt.Printf("\n(no session data)\n")
		sortTasksByTime(orphanTasks)
		for j, t := range orphanTasks {
			prefix := "  ├──"
			if j == len(orphanTasks)-1 {
				prefix = "  └──"
			}
			printTaskTreeLine(prefix, t)
		}
	}

	if len(sessionTasks) == 0 && len(orphanTasks) == 0 {
		fmt.Println("No tasks to display.")
	}
	fmt.Println()
	return nil
}

// printTaskLine 以 flat 格式打印单个 task。
func printTaskLine(s *taskpipeline.TaskState) {
	status := "active"
	if s.CompletedAt != nil {
		status = "completed"
	}
	startTime := s.StartedAt.Format("01-02 15:04")
	fmt.Printf("  %s  %-25s %s\n", startTime, s.TaskRef, status)
}

// printTaskTreeLine 以 tree 格式打印单个 task。
func printTaskTreeLine(prefix string, s *taskpipeline.TaskState) {
	startTime := s.StartedAt.Format("15:04")
	status := "✅"
	if s.CompletedAt == nil {
		status = "🔄"
	}
	summary := ""
	if s.Summary != "" && s.Summary != s.TaskRef {
		summary = fmt.Sprintf(" — %s", s.Summary)
	}
	fmt.Printf("%s %s %-25s %s%s\n", prefix, startTime, s.TaskRef, status, summary)
}

// findLatestTaskTime 返回一组 task 中最近的时间。
func findLatestTaskTime(tasks []*taskpipeline.TaskState) time.Time {
	var latest time.Time
	for _, t := range tasks {
		if t.CompletedAt != nil && t.CompletedAt.After(latest) {
			latest = *t.CompletedAt
		}
		if t.StartedAt.After(latest) {
			latest = t.StartedAt
		}
	}
	return latest
}

// sortTasksByTime 按开始时间排序 task（最旧在前）。
func sortTasksByTime(tasks []*taskpipeline.TaskState) {
	slices.SortFunc(tasks, func(a, b *taskpipeline.TaskState) int {
		return a.StartedAt.Compare(b.StartedAt)
	})
}
