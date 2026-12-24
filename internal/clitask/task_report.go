package clitask

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/projectroot"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
	"github.com/spf13/cobra"
)

// task_report.go — oracle-pipeline L5：一站式交付验收单。用户的出口站从「拼
// task status / trace / act show / score 四条命令」变成一条命令：考卷逐条结果
// （带层级）、证据强度与事实清单、未验证面、残留风险、考卷披露（manual 层/held-out/
// spec 审批）、逃生舱库存、审查状态——每条声明都给复现入口。证据束字段
// （UntestedAreas/RemainingRisks）由完成事实采集（BuildTaskEvidence）落盘，本命令只组装渲染。

var taskReportCmd = &cobra.Command{
	Use:   "report [--ref <ref>] [--json]",
	Short: "交付验收单：考卷逐条结果+证据、未验证面、残留风险、逃生舱库存（验收方单页视图）",
	Long: `一站式交付验收单（oracle-pipeline L5）：把散落在 TaskState / checklog / act
的交付证据组装成验收方单页视图——

  考卷（验收标准）：逐条 层级/命令/期望/结果，来源分布（spec-extract/start/
    conventions/manual 四级考卷梯）
  证据强度与事实清单：判据通过、红先绿、deterministic vs agent-claim 占比
  未验证面：无配对测试的改动源文件（UntestedAreas——高可信=证据+显式披露未验证面）
  残留风险：完成时仍 open 的 findings（RemainingRisks）
  考卷披露：manual 层存在告警、held-out 保留集、钉了 change 时的「已钉 change（<id>）——以 change 产物为准」（JSON pinned_change）、spec 产物 human 档审批态
  逃生舱库存 / 审查状态 / 复现入口

--json 输出结构化形态（供面板/脚本消费）。`,
	RunE: runTaskReport,
}

func init() {
	Root.AddCommand(taskReportCmd)
	taskReportCmd.Flags().String("ref", "", "指定任务 ref（缺省取活跃任务；已完成的任务须 --ref）")
	taskReportCmd.Flags().Bool("json", false, "结构化 JSON 输出")
}

// taskReportJSON 是 --json 的结构化形态——人读渲染的单一数据源（renderTaskReport
// 消费同一结构，两侧永不漂移）。
type taskReportJSON struct {
	TaskRef          string                             `json:"task_ref"`
	Branch           string                             `json:"branch,omitempty"`
	Kind             string                             `json:"kind,omitempty"`
	Completed        bool                               `json:"completed"`
	Acceptance       []taskpipeline.AcceptanceCriterion `json:"acceptance"`
	TierCounts       map[string]int                     `json:"tier_counts"`
	HasManualTier    bool                               `json:"has_manual_tier"`
	Evidence         *tasktypes.TaskEvidence            `json:"evidence,omitempty"`
	EvidenceStrength string                             `json:"evidence_strength,omitempty"`
	Deterministic    int                                `json:"deterministic"`
	AgentClaim       int                                `json:"agent_claim"`
	UntestedAreas    []string                           `json:"untested_areas,omitempty"`
	// RepoHasGoTestFiles 用于把「未验证面：无」说得诚实：仓库里连 Go 测试文件（*_test.go）都没有时，
	// 不能写「改动源码均有配对测试」（dogfood 实测：无测试文件的仓库拿到了这句断言）。
	// nil 表示扫描失败（读不到不等于没有）——此时退回原句。
	RepoHasGoTestFiles *bool `json:"repo_has_go_test_files,omitempty"`
	// EscapeDebt 是逃生换来的未验证面（价-1a）：每个验证类逃生 gate 一条人读
	// 披露行——escape 免门禁不免诚实性，验收方在未验证面一屏可见。
	EscapeDebt        []string       `json:"escape_debt,omitempty"`
	RemainingRisks    []string       `json:"remaining_risks,omitempty"`
	Escapes           map[string]int `json:"escapes,omitempty"`
	ReviewPassed      bool           `json:"review_passed"`
	ReviewRounds      int            `json:"review_rounds"`
	ChecklistDone     int            `json:"checklist_done"`
	ChecklistTotal    int            `json:"checklist_total"`
	HeldoutRegistered bool           `json:"heldout_registered"`
	HeldoutProbeErr   string         `json:"heldout_probe_err,omitempty"`
	HasSpecArtifact   bool           `json:"has_spec_artifact"`
	// PinnedChange 是任务启动时钉住的 change id（task start --change）：change 产物
	// 就是这条任务的产物链，交付单必须披露它，而不是笼统写「无 spec 产物」。
	PinnedChange   string `json:"pinned_change,omitempty"`
	SpecApprovalBy string `json:"spec_approval_by,omitempty"`
	// SelfSupplied counts forge-unverifiable self-supplied assertions
	//（价-1c：review self-refresh / regression --none / reset-loop 注记）。
	SelfSupplied int `json:"self_supplied,omitempty"`
	// SelfReviewRound marks that a review stamp came from a producer session
	//（价-1b：report 审查行的自审披露）。
	SelfReviewRound bool `json:"self_review_round,omitempty"`
	// DocReviewLine 是 L2 文档回检的一行人读披露（1.87.2 dogfood 发现：complete 有 doc gate，
	// 但交付单看不到回检分数/轮次/评审者，验收方无法据此决定抽查深度）。
	DocReviewLine string `json:"doc_review_line,omitempty"`
	// RedFirstLine / ReviewChainLine 是 red-first-evidence 的两行人读事实：
	// 先失败证明是否成立、评审者是谁/第几轮/承接了多少未闭合项。
	RedFirstLine    string `json:"red_first_line,omitempty"`
	ReviewChainLine string `json:"review_chain_line,omitempty"`
	// GoalContractLine 是 goal 契约豁免的一行人读披露（任务设置了 --goal-contract disable 时才有）：
	// 这个豁免 agent 自己就能设置，理由必须随交付单走到评审眼前。
	GoalContractLine string `json:"goal_contract_line,omitempty"`
	// TrajectoryLine 是轨迹观测（2026-11-20）：耗时与步数来自 checklog 的
	// duration_ms/steps/attempt，回答「验收/评审各花了多久、跑了几轮」。
	TrajectoryLine string   `json:"trajectory_line,omitempty"`
	SpecApprovedAt string   `json:"spec_approved_at,omitempty"`
	Repro          []string `json:"repro"`
	// ReqCoverage is the requirement-ID coverage (reqtrace.go); nil when the
	// task never adopted requirement IDs.
	//
	// ReqCoverage 是需求 ID 覆盖（reqtrace.go）；任务未采用需求 ID 时为 nil。
	ReqCoverage *taskpipeline.RequirementCoverage `json:"req_coverage,omitempty"`
}

// runTaskReport 加载任务状态与 checklog，组装 taskReportJSON 后按 --json 或人读
// 渲染输出。
func runTaskReport(cmd *cobra.Command, args []string) error {
	root, err := projectroot.Find()
	if err != nil {
		return err
	}
	explicitRef, _ := cmd.Flags().GetString("ref")
	asJSON, _ := cmd.Flags().GetBool("json")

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
		return fmt.Errorf("no active task（已完成的任务请用 --ref <task-ref> 指定）")
	}

	rep, err := buildTaskReport(root, state)
	if err != nil {
		return err
	}
	if asJSON {
		body, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(body))
		return nil
	}
	fmt.Print(renderTaskReport(rep))
	return nil
}

// buildTaskReport 从 TaskState + checklog 组装报告数据。纯组装不改状态。
func buildTaskReport(root string, state *taskpipeline.TaskState) (*taskReportJSON, error) {
	rep := &taskReportJSON{
		TaskRef:            state.TaskRef,
		Branch:             state.Branch,
		Kind:               state.Kind,
		Completed:          state.CompletedAt != nil,
		Acceptance:         state.Acceptance,
		TierCounts:         taskpipeline.AcceptanceTierCounts(state.Acceptance),
		HasManualTier:      taskpipeline.HasManualTierAcceptance(state.Acceptance),
		Evidence:           evidenceFor(state),
		ReviewPassed:       state.ReviewPassed,
		ReviewRounds:       len(state.ReviewRounds),
		RepoHasGoTestFiles: goTestFilesPtr(root),
		Repro: []string{
			fmt.Sprintf("forge task verify-acceptance --ref %s", state.TaskRef),
			fmt.Sprintf("forge task status --ref %s", state.TaskRef),
		},
	}
	for _, item := range state.Checklist {
		rep.ChecklistTotal++
		if item.Done {
			rep.ChecklistDone++
		}
	}

	// 证据链（完成事实之外的实时口径：进行中任务也能看当前强度）。读失败如实标注
	//（审查 P2-3：「读不到」不得渲染成「零证据」——两者对验收方含义不同）。
	if entries, err := checklog.LoadForTask(root, state.TaskRef); err == nil {
		ec := checklog.BuildEvidenceChain(entries, state.TaskRef)
		rep.EvidenceStrength = ec.Strength().String()
		rep.Deterministic = ec.Deterministic
		rep.AgentClaim = ec.AgentClaim
		escapes := map[string]int{}
		debts := map[string]int{}
		for i := range entries {
			e := &entries[i]
			if e.Check != checklog.CheckEscapeHatch {
				continue
			}
			g := checklog.EscapeGateOf(e)
			if g == "" {
				g = "(legacy)"
			}
			escapes[g]++
			// 哪些逃生只进库存、不产债行：节奏门禁的逃生；escapeNoDebt 里列明的门禁，
			// 但免除的条件必须真的成立——red-first 只有在「先失败证明」一行确实披露了
			// 这次豁免时才免（见 reportDisclosesRedFirstWaiver）。
			if checklog.IsRhythmEscape(e) {
				continue
			}
			if _, exempt := escapeNoDebt[g]; exempt {
				if g != taskpipeline.EscapeGateRedFirst || reportDisclosesRedFirstWaiver(state) {
					continue
				}
			}
			debts[g]++
		}
		if len(escapes) > 0 {
			rep.Escapes = escapes
			// 价-1a（逃生→未验证面）：每个验证类逃生都是一块被免掉的门禁——按
			// 「override 免的是门禁，不免报告的诚实性」原则转化为显式未验证面
			// 条目（验收方扫未验证面即可见，不必翻 checklog 逃生库存）。
			// 没有登记说明的门禁给一条通用说明，不静默略过：略过的话，新增一个写入方、
			// 忘了登记，它就从交付单上消失（held-out 曾因此从未出现在这里）。
			for gate, n := range debts {
				rep.EscapeDebt = append(rep.EscapeDebt, fmt.Sprintf("[%s×%d] %s", gate, n, escapeDebtDesc(gate)))
			}
			sort.Strings(rep.EscapeDebt)
		}
	} else {
		rep.EvidenceStrength = "unknown（checklog 不可读：" + err.Error() + "）"
	}

	// 证据束披露字段：完成事实清单（Evidence，缺失时由 BuildTaskEvidence 现算）直接
	// 提供未验证面与残留风险；老任务没有事实清单时残留风险回落 open findings 原始清单。
	if ev := evidenceFor(state); ev != nil {
		if len(ev.UntestedAreas) > 0 {
			rep.UntestedAreas = ev.UntestedAreas
		}
		if len(ev.RemainingRisks) > 0 {
			rep.RemainingRisks = ev.RemainingRisks
		}
	} else {
		for _, f := range state.Findings {
			// open（含旧 findings 的空 severity）才算残留，fixed/wontfix 不是。
			if f.Status == "open" {
				rep.RemainingRisks = append(rep.RemainingRisks, formatFindingRisk(f))
			}
		}
	}

	// 考卷披露：held-out 保留集是否在册（只读探针，不跑——读失败与「未登记」
	// 分开披露，不向 understatement 方向错）；spec 产物 human 档审批态。
	if held, herr := taskpipeline.HeldoutRegistered(root, state.TaskRef); herr != nil {
		rep.HeldoutProbeErr = herr.Error()
	} else {
		rep.HeldoutRegistered = held
	}
	// 价-1c（self-supplied 申辩档）：forge 无法验证的自供文本统一计数——
	// review re-review（源码变更后由同一个 reviewer 复审，结论由它自述）、
	// finding-regression --none 申辩、reset-loop 人工裁决注记。披露不定价，
	// 验收方据此决定抽查深度。
	if ssEntries, serr := checklog.LoadForTask(root, state.TaskRef); serr == nil {
		rep.SelfSupplied = countSelfSupplied(ssEntries)
		rep.SelfReviewRound = taskpipeline.HasSelfReviewRow(root, state.TaskRef, "code-review")
	}
	if state.GoalContract != nil && state.GoalContract.Change != "" {
		rep.PinnedChange = state.GoalContract.Change
	}
	if _, ok := state.SpecArtifacts["spec"]; ok {
		rep.HasSpecArtifact = true
		if apr, ok := state.ArtifactApprovals["spec"]; ok {
			rep.SpecApprovalBy = apr.By
			rep.SpecApprovedAt = apr.At.Format("2006-01-02 15:04")
		}
	}
	if cov := taskpipeline.TaskRequirementCoverage(root, state); cov.HasTraceData() {
		rep.ReqCoverage = &cov
	}
	if d := state.DocReview; d != nil && !d.ReviewedAt.IsZero() {
		verdict := "pass"
		if !d.Passed {
			verdict = "fail"
		}
		reviewer := d.Reviewer
		if reviewer == "" {
			reviewer = "未记录评审者"
		}
		rep.DocReviewLine = fmt.Sprintf("L2 %s（score %d，round %d，%s）", verdict, d.RubricScore, d.Round, reviewer)
		if d.SelfReview || d.Reviewer == "" {
			rep.DocReviewLine += " · 自查（独立性未校验）"
		}
	}
	// 逃生舱留痕必须与「有无红记录」解耦：--allow-empty-criteria 的典型场景正是
	// 零判据零红记录，拼在 len(RedAttempts)>0 分支里等于最该披露时恰好不出现
	// （review-rfe-1 P3-d 实证）。
	hatchNotes := make([]string, 0, 2)
	if state.AllowGreen {
		hatchNotes = append(hatchNotes, "--allow-green 留痕")
	}
	if state.AllowEmptyCriteria {
		hatchNotes = append(hatchNotes, "--allow-empty-criteria 留痕")
	}
	suffix := ""
	if len(hatchNotes) > 0 {
		suffix = "；" + strings.Join(hatchNotes, "；")
	}
	switch {
	case strings.TrimSpace(state.RedFirstWaived) != "" && len(state.RedAttempts) == 0:
		// 豁免不是「没登记」：理由必须随交付单走到评审眼前，否则显式豁免退化成静默跳过。
		rep.RedFirstLine = "豁免登记（理由：" + strings.TrimSpace(state.RedFirstWaived) + "）——本次没有先失败证明" + suffix
	case len(state.RedAttempts) > 0:
		// 被豁免的记录单独计数：它们没有跑到测试，不是有效的先失败证明。任务设置了豁免
		// （--red-first disable）时，完成检查放行这些记录；交付单必须同样把它们标出来，
		// 否则读起来像是「有一条先失败证明，只是还没转绿」。依据是每条记录自身是否跑到了
		// 测试，不看任务有没有设置豁免——本来有效的记录不能被算成已豁免。
		red, turned, waived := 0, 0, 0
		for _, r := range state.RedAttempts {
			if r.Exit == 0 {
				continue
			}
			red++
			if taskpipeline.RedNeverReachedReason(r) != "" {
				waived++
				continue
			}
			if hasPassingGreen(state, strings.TrimSpace(r.Run)) {
				turned++
			}
		}
		// 跑到了测试的记录数是 red-waived：已豁免的记录不是有效的先失败证明，不计入。
		rep.RedFirstLine = fmt.Sprintf("%d 条（开工时失败 %d，其中 %d 条跑到了测试），已转绿 %d", len(state.RedAttempts), red, red-waived, turned) + suffix
		if waived > 0 {
			if taskpipeline.RedFirstOverridden(state.Overrides) {
				rep.RedFirstLine += fmt.Sprintf("；另有 %d 条没有跑到测试、已豁免（不算有效的先失败证明；理由：%s）", waived, strings.TrimSpace(state.Overrides.RedFirstReason))
			} else {
				rep.RedFirstLine += fmt.Sprintf("；另有 %d 条没有跑到测试（按现行规则无效，完成时会被拒绝）", waived)
			}
		}
		if strings.TrimSpace(state.RedFirstWaived) != "" {
			// 既有红记录又有豁免：不能只说豁免，已有证据必须一起露出来。
			rep.RedFirstLine += "；另有豁免登记（理由：" + strings.TrimSpace(state.RedFirstWaived) + "）"
		}
	case len(state.Acceptance) > 0:
		rep.RedFirstLine = "未登记（判据开工时没失败过——测试先行的机械证据缺失；用 --accept-red 登记先失败判据）" + suffix
	case len(hatchNotes) > 0:
		rep.RedFirstLine = "未登记（任务没有登记验收判据）" + suffix
	}
	// goal 契约的豁免：与先失败证明的豁免一致，理由随交付单走到评审眼前。只在任务设置了
	// 豁免时出现；没有设置的 task 不多出这一行。
	if taskpipeline.GoalContractOverridden(state.Overrides) {
		rep.GoalContractLine = "已豁免（实现门禁不再因 goal 契约被改动或读不到而拒绝；理由：" +
			strings.TrimSpace(state.Overrides.GoalContractReason) + "）"
	}
	if n := len(state.ReviewRounds); n > 0 {
		last := state.ReviewRounds[n-1]
		reviewerRaw := strings.TrimSpace(last.Reviewer)
		reviewer := reviewerRaw
		if reviewer == "" {
			reviewer = "未记录评审者"
		}
		line := fmt.Sprintf("%s（第 %d 轮）", reviewer, n)
		if last.OpenFindings+last.ClosedFindings > 0 {
			line += fmt.Sprintf(" · 本轮未闭合 %d / 已关闭 %d", last.OpenFindings, last.ClosedFindings)
		}
		if n > 1 && state.ReviewRounds[n-2].OpenFindings > 0 {
			line += fmt.Sprintf(" · 上轮未闭合 %d", state.ReviewRounds[n-2].OpenFindings)
		}
		if last.CriteriaReviewed != nil {
			line += fmt.Sprintf(" · 认领判据 %d/%d 条", *last.CriteriaReviewed, len(state.Acceptance))
		}
		rotations := 0
		for _, r := range state.ReviewRounds {
			if r.RotatedFrom != "" {
				rotations++
			}
		}
		if rotations > 0 {
			line += fmt.Sprintf(" · 换人 %d 次", rotations)
		}
		// 独立性只能靠「实现者 ≠ 评审者」验证：没登记实现者时如实说未验证，
		// 而不是默认独立（同 id 自批的风险由 task start --agent 记录来暴露）。
		if state.Implementer != "" {
			// 用原始值判定：空 reviewer 先被替换成「未记录评审者」再比较，会得出
			// 假的「独立」结论（review-rfe-1 P1-a）。
			verdict := "独立"
			switch {
			case reviewerRaw == "":
				verdict = "评审者未记录（独立性未验证）"
			case strings.EqualFold(strings.TrimSpace(state.Implementer), reviewerRaw):
				verdict = "与实现者同一 id（独立性未通过）"
			}
			line += fmt.Sprintf(" · 实现者 %s（%s）", state.Implementer, verdict)
		} else {
			line += " · 实现者未记录（独立性未验证）"
		}
		rep.ReviewChainLine = line
	}
	rep.TrajectoryLine = buildTrajectoryLine(root, state.TaskRef)
	return rep, nil
}

// countSelfSupplied 统计任务 checklog 里的自供申辩信号（价-1c）。
func countSelfSupplied(entries []checklog.Entry) int {
	n := 0
	for _, e := range entries {
		switch {
		case e.Check == checklog.CheckReviewPass && strings.Contains(e.Detail, "re-review"):
			n++
		case e.Check == checklog.CheckEscapeHatch && checklog.EscapeGateOf(&e) == "finding-regression":
			n++
		case taskpipeline.IsLoopResetEntry(&e):
			// reset-loop 人工裁决注记：识别口径与写入方 ResetLoopExhaustion 同源
			//（旧实现按 escape-hatch + "reset-loop" 匹配，从未命中真实行）。
			n++
		}
	}
	return n
}

// formatFindingRisk 渲染单条 open finding 为「severity: content」残留风险行
// （与证据束 RemainingRisks 同格式——两侧消费同一渲染口径）。
func formatFindingRisk(f tasktypes.Finding) string {
	if f.Severity == "" {
		return f.Content
	}
	return fmt.Sprintf("%s: %s", f.Severity, f.Content)
}

// renderTaskReport 人读渲染。纯函数（消费 taskReportJSON，测试可断言全文）。
func renderTaskReport(rep *taskReportJSON) string {
	var b strings.Builder
	status := "进行中"
	if rep.Completed {
		status = "已完成"
	}
	fmt.Fprintf(&b, "╭─ 交付验收单: %s（%s", rep.TaskRef, status)
	if rep.Branch != "" {
		fmt.Fprintf(&b, "，分支 %s", rep.Branch)
	}
	fmt.Fprintf(&b, "）\n")

	// 考卷。
	passed := 0
	for _, c := range rep.Acceptance {
		if c.Passed {
			passed++
		}
	}
	fmt.Fprintf(&b, "│\n│ 考卷（验收标准 %d/%d 通过） 来源：%s\n", passed, len(rep.Acceptance), formatTierCounts(rep.TierCounts))
	for i, c := range rep.Acceptance {
		mark := "❌"
		if c.Passed {
			mark = "✅"
		}
		exp := c.Expected
		if exp == "" {
			exp = "(退出码 0)"
		}
		fmt.Fprintf(&b, "│   %s [%d] (%s) %s :: %s\n", mark, i+1, taskpipeline.FormatAcceptanceTier(c.Source), c.Run, exp)
		if !c.Passed && c.Output != "" {
			out := c.Output
			if lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n"); len(lines) > 0 {
				for _, l := range lines {
					if l = strings.TrimSpace(l); l != "" {
						fmt.Fprintf(&b, "│        %s\n", l)
						break // 只取失败输出首行——验收单要可扫读，全文在 --json
					}
				}
			}
		}
	}

	// 事实清单（不评分）。
	fmt.Fprintf(&b, "│\n│ 事实清单：")
	if rep.Evidence != nil {
		fmt.Fprintf(&b, "判据 %d（通过 %d）· 红先绿 %d/%d",
			rep.Evidence.Criteria, rep.Evidence.CriteriaPassed,
			rep.Evidence.RedFirstClosed, rep.Evidence.RedFirstTrials)
		if rep.Evidence.RedFirstExcused > 0 {
			// 被豁免的红记录不计入前面的红先绿计数。紧跟在那个数字后面写：不写出来，读的人
			// 会以为它们不存在；离得太远，读的人不知道它在说哪个数字。
			fmt.Fprintf(&b, "（另有 %d 条红记录没有跑到测试、已豁免，不计入红先绿）", rep.Evidence.RedFirstExcused)
		}
		fmt.Fprintf(&b, " · 评审 %d 轮", rep.Evidence.ReviewRounds)
		if rep.Evidence.ReviewScore != nil {
			fmt.Fprintf(&b, "（score %d）", *rep.Evidence.ReviewScore)
		}
		if rep.Evidence.Escapes > 0 {
			fmt.Fprintf(&b, " · 逃生 %d 次", rep.Evidence.Escapes)
		}
		fmt.Fprintf(&b, "\n")
	} else {
		fmt.Fprintf(&b, "未登记\n")
	}

	// 未验证面（高可信=证据+显式披露未验证面）。逃生债（价-1a）并入本段——
	// 被免掉的门禁就是没验证的面。
	fmt.Fprintf(&b, "│ 未验证面：")
	untested := len(rep.UntestedAreas)
	switch {
	case untested > 0:
		fmt.Fprintf(&b, "%d 个改动源文件无配对测试\n", untested)
		for _, f := range rep.UntestedAreas {
			fmt.Fprintf(&b, "│   - %s\n", f)
		}
	case rep.Evidence == nil && len(rep.EscapeDebt) == 0:
		fmt.Fprintf(&b, "未知（未采集完成事实——complete 时计算）\n")
	case rep.Evidence == nil:
		// 未采集完成事实但有逃生债：债面照报（读不到不等于没有）。
	default:
		if len(rep.EscapeDebt) == 0 {
			switch {
			case rep.RepoHasGoTestFiles == nil:
				// 扫描失败：读不到不等于没有，退回原句（不新增断言）。
				fmt.Fprintf(&b, "无（改动源码均有配对测试）\n")
			case *rep.RepoHasGoTestFiles:
				fmt.Fprintf(&b, "无（改动源码均有配对测试）\n")
			default:
				fmt.Fprintf(&b, "无（本仓库未检测到 Go 测试文件（*_test.go）——若改动过源码，配对测试缺失）\n")
			}
		}
	}
	for _, d := range rep.EscapeDebt {
		fmt.Fprintf(&b, "│   ⚠ 逃生债 %s\n", d)
	}
	// 需求覆盖（reqtrace.go）：未验证需求与 manual 层披露并列——都是「考卷没盖住的面」。
	if rep.ReqCoverage != nil {
		for _, line := range strings.Split(taskpipeline.FormatRequirementCoverage(*rep.ReqCoverage), "\n") {
			fmt.Fprintf(&b, "│ %s\n", strings.TrimSpace(line))
		}
	}

	// 残留风险。
	fmt.Fprintf(&b, "│ 残留风险：")
	if len(rep.RemainingRisks) == 0 {
		fmt.Fprintf(&b, "无未决 finding\n")
	} else {
		fmt.Fprintf(&b, "%d 条 open\n", len(rep.RemainingRisks))
		for _, r := range rep.RemainingRisks {
			fmt.Fprintf(&b, "│   - %s\n", r)
		}
	}

	// 考卷披露。
	if rep.HasManualTier {
		fmt.Fprintf(&b, "│ ⚠ 考卷披露：含事后补登标准（manual 层）——部分考卷在实现者看过代码之后才写成\n")
	}
	heldout := "未登记"
	switch {
	case rep.HeldoutProbeErr != "":
		heldout = "读取异常（" + rep.HeldoutProbeErr + "）"
	case rep.HeldoutRegistered:
		heldout = "已登记"
	}
	fmt.Fprintf(&b, "│ 考卷披露：held-out 保留集 %s", heldout)
	switch {
	case rep.PinnedChange != "":
		fmt.Fprintf(&b, " · 产物链：已钉 change（%s）——以 change 产物为准\n", rep.PinnedChange)
	case rep.SpecApprovalBy != "":
		fmt.Fprintf(&b, " · spec 已由 %s 审批（%s）\n", rep.SpecApprovalBy, rep.SpecApprovedAt)
	case rep.HasSpecArtifact:
		fmt.Fprintf(&b, " · spec 产物未审批\n")
	default:
		fmt.Fprintf(&b, " · 无 spec 产物\n")
	}

	if rep.SelfSupplied > 0 {
		fmt.Fprintf(&b, "│ ⚠ 自供申辩：%d 条 forge 无法验证的自述（基线刷新 --note/--none 申辩/回环重置注记）——抽查建议\n", rep.SelfSupplied)
	}

	// 逃生舱库存。
	fmt.Fprintf(&b, "│ 逃生舱：")
	if len(rep.Escapes) == 0 {
		fmt.Fprintf(&b, "无\n")
	} else {
		parts := make([]string, 0, len(rep.Escapes))
		total := 0
		for g, n := range rep.Escapes {
			parts = append(parts, fmt.Sprintf("%s×%d", g, n))
			total += n
		}
		sort.Strings(parts)
		fmt.Fprintf(&b, "%d 次（%s）\n", total, strings.Join(parts, ", "))
	}

	// 审查与对账单。
	review := "未审"
	if rep.ReviewPassed {
		review = fmt.Sprintf("已过（%d 轮）", rep.ReviewRounds)
	}
	if rep.SelfReviewRound {
		review += " · ⚠ 含自审轮（盖章会话=改动生产者）"
	}
	fmt.Fprintf(&b, "│ 审查：%s · 对账单：%d/%d 勾\n", review, rep.ChecklistDone, rep.ChecklistTotal)
	if rep.TrajectoryLine != "" {
		fmt.Fprintf(&b, "│ 轨迹：%s\n", rep.TrajectoryLine)
	}
	if rep.RedFirstLine != "" {
		fmt.Fprintf(&b, "│ 先失败证明：%s\n", rep.RedFirstLine)
	}
	if rep.GoalContractLine != "" {
		fmt.Fprintf(&b, "│ 目标契约：%s\n", rep.GoalContractLine)
	}
	if rep.ReviewChainLine != "" {
		fmt.Fprintf(&b, "│ 评审连续性：%s\n", rep.ReviewChainLine)
	}
	if rep.DocReviewLine != "" {
		fmt.Fprintf(&b, "│ 文档回检：%s\n", rep.DocReviewLine)
	}

	// 复现。
	fmt.Fprintf(&b, "│\n│ 复现入口（验收方抽查通道）：\n")
	for _, r := range rep.Repro {
		fmt.Fprintf(&b, "│   %s\n", r)
	}
	fmt.Fprintf(&b, "╰─\n")
	return b.String()
}

// formatTierCounts 渲染「考卷来源」分布行（层级×数量，稳定排序）。
func formatTierCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "无标准"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s×%d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

// 逃生债的三张表。键必须与写入方落在 escape.gate 里的名字逐字一致——此前 held-out
// 的记录写的是 "held-out"，表里的键是 "heldout"，两处从引入起就没对上过。现在由
// TestEscapeDebtCoversEveryWriter 扫源码对账：现行写入方的每个门禁都要在下面前两张
// 表之一里，说明表里也不能有没有来历的键。

// escapeDebtText 是现行写入方会写的门禁 → 它免掉的是哪项验证（价-1a）。
var escapeDebtText = map[string]string{
	"acceptance-gate":                    "验收链（登记/新鲜度/质量）经逃生放行——考卷缺位或弱考卷未拦",
	"self-report":                        "checklist 自报一致性未核对——虚报进度形态未经检验",
	"held-out":                           "held-out 双套件 gap 检测经逃生跳过——测试泛化缺口未知",
	"finding-regression":                 "finding 的修复无回归测试（--none 申辩）——修复未自证",
	"goal-contract":                      "goal 契约在任务启动后被改动或读不到，经逃生放行——之后的目标没有重新钉过契约",
	taskpipeline.EscapeGateAllowGreen:    "先失败证明被 --allow-green 豁免：开工时红判据已经通过，没有有效的先失败证明",
	taskpipeline.EscapeGateEmptyCriteria: "带 --change 启动但零验收判据（--allow-empty-criteria）——考卷缺位",
	// red-first 的债行只在「先失败证明」一行没有披露这次豁免时出现（任务用同一个名字
	// 重开过）。正常情况下那一行已经写了，这里不重复。
	taskpipeline.EscapeGateRedFirst: "先失败证明已豁免：放行的是没有跑到测试的红记录，不算有效的先失败证明；这次豁免来自同名的上一次任务，没有出现在「先失败证明」一行里",
	// task-tree-guard 只在门禁这一层拦「任务锚在另一棵工作树上，却在当前目录过门禁」；
	// 它不检查文件写到哪里（写入拦截那一层早已删除）。措辞按实际行为写。
	"task-tree-guard": "错树守护经逃生关闭——门禁可能在任务锚定的工作树之外通过，门禁记录可能落在一棵空树上",
}

// escapeNoDebt 是刻意不产债行的门禁及原因。它们仍然进库存。
// red-first 的免除是有条件的：只有「先失败证明」一行确实披露了这次豁免时才免，
// 见 reportDisclosesRedFirstWaiver。
var escapeNoDebt = map[string]string{
	"work-activity":                 "节奏门禁：不替代任何验证声明",
	taskpipeline.EscapeGateRedFirst: "已由「先失败证明」一行披露（已豁免的记录不算有效的先失败证明）",
	"task-wild":                     "一次性小改的申报（declarative）——不是验证门禁的逃生，只进 checklog 全局流、不挂任务（不进任务交付单库存）",
}

// reportDisclosesRedFirstWaiver 报告交付单的「先失败证明」一行会不会写出 red-first 的豁免。
// 条件与那一行的拼装一致：任务设置了豁免，并且有没跑到测试、且带有命令的红记录
// （与写入方 taskpipeline.IsExcusedRedAttempt 同口径）。
//
// red-first 的逃生记录写进审计记录之后就一直留着，而那一行是按任务当前的状态拼的。
// 任务用同一个名字中止后重开时，新状态里没有那些红记录，那一行就不会提豁免——
// 这时债行不能按门禁名一律略过，否则这次豁免会从交付单上整个消失。
func reportDisclosesRedFirstWaiver(state *taskpipeline.TaskState) bool {
	if !taskpipeline.RedFirstOverridden(state.Overrides) {
		return false
	}
	for _, r := range state.RedAttempts {
		// 与写入方（taskpipeline.IsExcusedRedAttempt）同一口径：没有命令的记录不会写出审计记录。
		if strings.TrimSpace(r.Run) != "" && r.Exit != 0 && taskpipeline.RedNeverReachedReason(r) != "" {
			return true
		}
	}
	return false
}

// retiredEscapeDebtText 是对应门禁已删除的写入方的说明，只为读旧数据保留：
// 归档的 checklog 里还有这些门禁的记录，老的交付单仍要能说出它们免掉过什么。
var retiredEscapeDebtText = map[string]string{
	"gate-push":       "推送边界门禁经逃生跳过——未提交变更、cheat-scan、未消解的阻断都没在推送时复核（门禁已删除）",
	"skill-decisions": "改 SKILL.md 须记决策的检查经逃生跳过——决策记录未核查（检查已删除）",
	"unused-gate":     "internal/ 零引用导出未核查——实现了但没接线的代码经逃生进了交付",
	"test-coverage":   "改动源码的测试配对未核查——假绿面经逃生未检验",
	"artifact-chain":  "产物链漂移/审批执法经逃生跳过——考卷围栏与 spec 审批未核查",
	"doc-gate":        "文档 L1/L2 回检经逃生跳过——文档质量未核查",
	"hazard-pending":  "高危拦截悬账经逃生交付——存在未经人工确认的危险操作",
	"mutation-gate":   "mutation 抽样经逃生跳过——断言强度未检验（假绿面未知）",
}

// escapeDebtDesc 返回一条逃生债的说明。没有登记说明的门禁给一条通用说明，不静默略过：
// 没有结构化门禁名的旧记录也走这里——它们按文本认不出是节奏类时，保守当作验证类，
// 与证据强度的口径一致（未被识别的逃生按验证类封顶）。
func escapeDebtDesc(gate string) string {
	if d, ok := escapeDebtText[gate]; ok {
		return d
	}
	if d, ok := retiredEscapeDebtText[gate]; ok {
		return d
	}
	return "没有登记说明——这项逃生免掉的是哪项验证未核对，请查 escape 记录"
}

// repoHasGoTestFiles 扫仓库内是否存在 Go 测试文件（跳过 .git/vendor/node_modules），
// 供「未验证面」渲染区分「有配对测试体系」与「仓库里根本没有 Go 测试文件」。
// 返回 (found, known)：known=false 表示扫描失败（读不到不等于没有，调用方退回原句）。
func repoHasGoTestFiles(root string) (found, known bool) {
	known = true
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			known = false
			return nil
		}
		if d == nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, known
}

// goTestFilesPtr 把扫描结果转成三态指针：nil=扫描失败（退回原句）。
func evidenceFor(state *taskpipeline.TaskState) *tasktypes.TaskEvidence {
	if state.Evidence != nil {
		return state.Evidence
	}
	return taskpipeline.BuildTaskEvidence(".", state)
}

func goTestFilesPtr(root string) *bool {
	found, known := repoHasGoTestFiles(root)
	if !known {
		return nil
	}
	return &found
}

// buildTrajectoryLine 从 checklog 汇总本任务的耗时轨迹（验收/评审），回答
// 「各阶段花了多久」——此前只能拿墙钟差猜。只读落章条目、不改状态。
func buildTrajectoryLine(root, taskRef string) string {
	if taskRef == "" {
		return ""
	}
	entries, err := checklog.LoadAll(root)
	if err != nil {
		return ""
	}
	var acc, rev int
	var accLast, revLast checklog.Entry
	for _, e := range entries {
		if e.TaskRef != taskRef || e.DurationMS <= 0 {
			continue
		}
		switch e.Check {
		case taskpipeline.CheckNameAcceptance:
			acc++
			accLast = e
		case checklog.CheckReviewPass:
			rev++
			revLast = e
		}
	}
	var parts []string
	if acc > 0 {
		parts = append(parts, fmt.Sprintf("验收 %d 轮（末轮 %s·%d 条判据）", acc, durMS(accLast.DurationMS), accLast.Steps))
	}
	if rev > 0 {
		parts = append(parts, fmt.Sprintf("评审 %d 轮（末轮 %s）", rev, durMS(revLast.DurationMS)))
	}
	if len(parts) == 0 {
		return "未记录（旧条目没有 duration_ms）"
	}
	return strings.Join(parts, " · ")
}

func durMS(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}
