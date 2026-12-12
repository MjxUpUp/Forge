package taskpipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/MjxUpUp/Forge/internal/checklog"
)

// CheckNameDocsConsistency 是 task-complete 的 docs-consistency advisory 的 checklog 名，
// 让 trace 即使 gate 通过（advisory，永不阻塞）也能照出 drift 信号。
const CheckNameDocsConsistency checklog.CheckName = "docs-consistency-gate"

// CheckNameReviewSnapshot 是 review-snapshot fail-open 场景的 checklog 名——
// fail-open case (审查基线 commit 不可达，amend/rebase 改写历史）。fail-open 是设计本意
// （amend 是正常工作流，强复审会死循环），但必须落盘留痕——让 score/dashboard 能反映
// 「该任务靠 fail-open 而非真复审通过」，事后可追溯，而非只 stderr 一闪而过。
const CheckNameReviewSnapshot checklog.CheckName = "review-snapshot-failopen"

// CheckNameTelemetryMissing 是 work-activity 遥测缺失降级的 checklog 名（host 的
// PostToolUse 分发未接，如 kimi）：两条遥测通道（toollog + hook 分发的 checklog 条目）
// 都为空，此时 work-activity 硬门禁是 100% 误报，降级为 advisory。落盘让
// score/dashboard/trace 能看到该 gate 是在遥测降级下放行的，而非有真实工作活动。
const CheckNameTelemetryMissing checklog.CheckName = "telemetry-missing"

// CheckNameBranchUnmerged 是 task-complete 分支归属 advisory 的 checklog 名：完成时
// 任务的 feature 分支尚未合入主干——「完成」不等于「交付」。仅 advisory，永不阻塞。
const CheckNameBranchUnmerged checklog.CheckName = "branch-unmerged"

// CheckNameGoalOutputMismatch 是 task-complete 目标↔产出粗匹配 advisory 的 checklog
// 名：任务标题与实改文件零关键词交集——交付内容可能有误的信号。仅 advisory，永不阻塞。
const CheckNameGoalOutputMismatch checklog.CheckName = "goal-output-mismatch"

// CheckNameUncommittedAtComplete 是 task-complete 提交顺序 advisory 的 checklog
// 名：complete 时工作区仍有未提交变更——协议规定的顺序是门禁与验收 → git commit →
// forge task complete（complete 会清空 active task ref，之后的源码写入脱离任务
// 追踪/保护）。2026-08-17 实证：某会话门禁全过后先 complete、32 分钟后才
// commit——侥幸零实质损害（其间无写入），但窗口真实存在。仅 advisory，永不阻塞。
const CheckNameUncommittedAtComplete checklog.CheckName = "uncommitted-at-complete"

// CheckNameDependencyGate is the checklog name recorded when task-verify/task-complete BLOCKS on an
// undelivered upstream dependency. Matches the established "BLOCKED 必落盘" pattern (skill-decisions /
// test-coverage also record before blocking) so score / dashboard / forge trace can see a task
// repeatedly stalling at the gate waiting on an upstream — otherwise that repeated-stall signal is
// invisible and indistinguishable from "never attempted".
//
// CheckNameDependencyGate 是 task-verify/task-complete 因上游依赖未交付而 BLOCKED 时记的 checklog 名。
// 对齐既有的「BLOCKED 必落盘」模式（skill-decisions / test-coverage 阻断前也落盘），使 score /
// dashboard / forge trace 能照出任务反复卡在门禁等上游——否则该反复停滞信号不可见，与「从未尝试」无法区分。
const CheckNameDependencyGate checklog.CheckName = "dependency-gate"

// recordAudit 落盘 checklog 条目并让落盘失败可听见：checklog.Record 的 error 极易
// 被丢掉（调用读起来像纯副作用），但落盘证据不可缺——dashboard/trace 都读
// 这些条目，静默写失败会让「task 为何卡在某门禁」无信号。按包内既有 warning 风格
// 打 stderr 后继续：审计自身绝不阻断门禁。
//
// 归因补全（docs/design/harness-fixes-a-g-2026-09.md E.2/E.4）：条目带 TaskRef 时按
// 任务状态回填——SessionID 为空取任务创建会话（乙机 59% 的 checklog 行无 session，
// 结论的会话级读方只能靠 TaskRef 归属）；任务已封印（task-complete 门禁已过）则打
// Meta[post_seal]=true，行保留供 trace，结论按 SealedAt 截断不计。状态读失败
// 静默跳过——补全是尽力而为，审计行本身绝不因它丢失。
func recordAudit(root string, entry *checklog.Entry) {
	annotateAttribution(root, entry)
	if err := checklog.Record(root, entry); err != nil {
		fmt.Fprintf(os.Stderr, "[forge] warning: checklog record failed: %v\n", err)
	}
}

// annotateAttribution backfills SessionID from the task's creating session and flags rows landing after the evidence seal; best-effort — a missing task is silent, a read error is warned so the probe's absence stays attributable.
//
// annotateAttribution 按 TaskRef 对应的任务状态回填 SessionID 并标记 post_seal。尽力而为：
// 任务不存在（正常，如无 ref 的观察行）静默；状态文件读失败打 stderr——post_seal 是
// M 度量 E1 的数据源，IO 失败导致的「未打标」若无迹可查会被审计误读为「未封印」。
// 成本：每条带 TaskRef 的审计行一次小 JSON 读；门禁运行每次数十行、进程秒级，远低于
// hook 热路径（那边解析一次 state 后复用）。
func annotateAttribution(root string, entry *checklog.Entry) {
	if entry == nil || entry.TaskRef == "" {
		return
	}
	state, err := LoadTaskState(root, entry.TaskRef)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "[forge] warning: attribution annotate skipped for %s: %v\n", entry.TaskRef, err)
		}
		return
	}
	if state == nil {
		return
	}
	if entry.SessionID == "" {
		entry.SessionID = state.SessionID
	}
	if state.EvidenceSealed() {
		if entry.Meta == nil {
			entry.Meta = map[string]string{}
		}
		entry.Meta[checklog.MetaKeyPostSeal] = "true"
	}
}

// taskStartReadGraceWindow 限定 task 的 StartedAt 之前多久的 Read 仍计作
// read-before-edit，用于恢复 task-start/Read race（见
// toolusage.ReadEditCountsGraceWindow）。60s 覆盖并行工具调用窗口——与
// `forge task start` 同时发出的 Read 可能落到前一 task 的 ref 下，和/或时间戳
// 早于 StartedAt，从而被排除出 ReadEditCounts(taskRef)。
const taskStartReadGraceWindow = time.Minute

// ExecuteResult carries the result of a single task gate execution.
//
// ExecuteResult 承载一次 task gate 执行的结果。
type ExecuteResult struct {
	GateID  string
	Passed  bool
	Message string
}

// ExecuteTaskGate runs the checks for a single task gate. auto gates
// (task-implement) execute the corresponding hook script here. non-auto gates
// only verify that the gate has been marked passed (the actual work is done by
// the AI agent).
//
// ExecuteTaskGate 执行单个 task gate 的检查。
// auto gate（task-implement）由本函数跑对应 hook 脚本。
// 非 auto gate 只校验该 gate 是否已被标记为通过（实际工作由 AI agent 完成）。
func ExecuteTaskGate(root string, gateID string, state *TaskState) (*ExecuteResult, error) {
	gate := GateByID(gateID)
	if gate == nil {
		return nil, fmt.Errorf("unknown task gate: %s", gateID)
	}

	// generic kind（调研/设计/纯接续任务）不走门禁检查——这些任务没有代码变更可编译/测试/审查，
	// 强制 3 道门禁会把「开个调研/接续任务」变成过门禁负担，与接续真相源低摩擦持久化的定位相悖。
	// kind 默认空/"code"仍走完整门禁（向后兼容：老 task 无 Kind 字段）。直接标通过，跳过前置
	// gate / 审查快照 / 工作活动 / advisory 全部检查——generic task 的价值在持久化的 plan/决策，
	// 不在门禁。complete 的事实采集也据此分流（见 cli/runTaskComplete）。
	if state.IsGeneric() {
		return &ExecuteResult{
			GateID:  gateID,
			Passed:  true,
			Message: fmt.Sprintf("%s - skipped (generic task: 走接续不走门禁)", gate.Name),
		}, nil
	}

	// 全 gate 共享前置（executor_check_common.go）：DependsOn 门禁（仅 verify/complete）+
	// 前置 gate 链。
	if err := checkDependsOnGate(root, gateID, state); err != nil {
		return nil, err
	}
	if err := checkPrerequisiteGates(gateID, state); err != nil {
		return nil, err
	}

	// task-complete 预检（executor_check_complete.go）：review 硬前置 + 快照一致性、
	// test-coverage 兜底，再到 complete 时的各 advisory。changedFiles 在兜底内算一次、
	// advisory 段复用（taskChangedFiles 起多个 git 子进程——不跑第二遍）。
	if gateID == GateComplete && state.CompletedAt == nil {
		if err := CheckCompleteReviewPrereqs(root, state); err != nil {
			return nil, err
		}
		// 验收前置（零验收 / 从未实跑 / 过期）不在 executor 层拦：这里的调用方有大量
		// 构造合成 state 的单测，拦了会把门禁语义和测试夹具耦死。CLI 的两条入口
		// （`task gate task-complete`、`task complete`）各自调 CheckCompleteAcceptancePrereqs。
		changedFiles := taskChangedFiles(root, state)
		CheckDesignTierEscalation(root, state, changedFiles)
		adviseCompleteDelivery(root, state, changedFiles)
	}

	// auto gate：跑实际检查
	if gate.Auto {
		result, err := runAutoChecks(root, gateID, state)
		if err != nil {
			return nil, fmt.Errorf("auto-check failed: %w", err)
		}
		return result, nil
	}

	// 非 auto gate：仅标记为通过
	// 实际工作由 AI agent 经 SKILL.md 指引完成

	// 非 auto gate 的工作活动检查（executor_check_activity.go）：跳过已完成 task（复检）
	// 和最后一个 gate（之后无工作阶段）。
	if !gate.Auto && state.CompletedAt == nil && len(state.History) > 0 && !isLastGate(gateID) {
		if err := checkWorkActivity(root, gateID, state); err != nil {
			return nil, err
		}
	}

	// 证据链 agent-claim（executor_check_common.go）：仅在 gate 实际通过且任务未完成时记录
	// （重检 completed 任务不重复声明）。
	if !gate.Auto && state.CompletedAt == nil {
		recordAgentClaimAudit(root, gateID, state)
	}

	return &ExecuteResult{
		GateID:  gateID,
		Passed:  true,
		Message: fmt.Sprintf("%s - passed (verified by AI agent)", gate.Name),
	}, nil
}

// PendingDependencies returns the subset of refs not yet delivered — the DependsOn gate's
// block list.
//
// PendingDependencies 返回尚未交付的 ref 子集——DependsOn 门禁的阻断清单。加载失败的 ref 计为
// pending：从未创建、已 abort、或拼错的依赖都非「已交付」，若放过会让 task 校验过一个断裂的依赖边。
// 返回的字符串原样保留入参 ref（在 BLOCKED 信息里拼接）；状态细节在 mine --blocked 处为人展开。
//
// 跨仓语义（多仓 workspace Option B，见 depref.go）：`<key>:<ref>` 条目经 LoadDepState 解析到
// forgedata.RootDir(key)/tasks——只读、无锁。保守规则延伸到跨仓：目标 task 缺失/不可读、或
// key 根本没有数据目录，一律计 PENDING（绝不静默放行）；阻断清单里落的是原样 key:ref，让用户
// 看清门禁在等哪个仓。
//
// API 分工（与 health.DeadlockedDependency 的双形态是有意为之，非 DRY 违反）：本函数接收 root + refs，
// 内部对每个 ref 跑 LoadDepState（per-ref 磁盘读、无缓存），返回裸 ref 列表——契合门禁侧的调用点
// （门禁已有 root，只需知道「卡住没」+阻断清单）。DeadlockedDependency 接收单个 TaskState + lookup 回调，
// 返回 (ref, bool)——契合 health 扫描侧（调用方可缓存/限定 scope/复用 state map）。门禁侧无须 state map
// （它只判本任务），故采 root 形态更直接；若未来门禁也需 deadlock 判定，可在调用点自建 lookup 复用，
// 不必在此统一两 API（强行统一会迫使门禁侧为「只判本任务」而构建无用 state map）。
func PendingDependencies(root string, refs []string) []string {
	var pending []string
	for _, ref := range refs {
		if ref == `` {
			continue
		}
		st, err := LoadDepState(root, ref)
		if err != nil || st == nil {
			pending = append(pending, ref)
			continue
		}
		if !st.IsDelivered() {
			pending = append(pending, ref)
		}
	}
	return pending
}

// runAutoChecks 跑 task gate 的自动化检查。
func runAutoChecks(root string, gateID string, state *TaskState) (*ExecuteResult, error) {
	switch gateID {
	case GateImplement:
		return checkImplement(root, state)
	default:
		return &ExecuteResult{
			GateID:  gateID,
			Passed:  true,
			Message: "no auto-checks defined",
		}, nil
	}
}

// hasCodeChanges 自 task 起算是否真有代码变更。
// 先查工作树变更，再查 untracked 新建文件，再查自 task 记录基准以来的新 commit。
// 基准优先用 state.HeadCommit（task start 时记录）——与分支无关，main/master 上的
// task 中途 commit（AGENTS.md 流程本身鼓励中段 commit）与 feature 分支走同一路径；
// HeadCommit 为空（legacy state）时才回落到 feature 分支的 base 分支探测。非 git
// 仓库优雅退化（返回 true 以免误判）。
func hasCodeChanges(root string, state *TaskState) bool {
	// 检查 1：工作树变更（含 staged 未 commit）
	cmd := exec.Command("git", "-C", root, "diff", "--stat", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return true // 非 git 仓库——放行
	}
	if len(strings.TrimSpace(string(out))) > 0 {
		return true
	}

	// 检查 1.5：untracked 文件——新建尚未 git add。`git diff HEAD` 看不到 untracked
	// 内容，故只新建了文件的任务会被硬拦成「no code changes」（2026-08-29 审查轮）。
	// --exclude-standard 排除被忽略的构建产物。任意 untracked 路径即算：本门禁问的是
	// 「任务动没动东西」而非「是不是源码」——刻意不复用 taskChangedFiles，其归属过滤
	// 可能丢掉非源码文件。探测失败不可判定——落到检查 2，不硬拦。
	out, err = exec.Command("git", "-C", root, "ls-files", "--others", "--exclude-standard").Output()
	if err == nil && len(strings.TrimSpace(string(out))) > 0 {
		return true
	}

	// 检查 2：自 task 记录基准以来的新 commit
	if state != nil {
		if state.HeadCommit != "" {
			// HeadCommit（task start 时记录）是精确基准——与 taskChangedFiles/scoring
			// 同源——且在 main/master 与 feature 分支上行为一致。此前此处按
			// Branch != main/master 设卡，main 分支 task 中途 commit 后会永远落入
			// 「no code changes」死锁。
			cmd = exec.Command("git", "-C", root, "diff", "--name-only", state.HeadCommit+"..HEAD")
			out, err = cmd.Output()
			if err != nil {
				// 基准不可达（amend/rebase 改写历史）——放行，不谎报「无代码改动」。
				return true
			}
			return len(strings.TrimSpace(string(out))) > 0
		}
		if state.Branch != "" && state.Branch != "main" && state.Branch != "master" {
			// 无 HeadCommit 的 legacy state：feature 分支上探测 base 分支
			for _, base := range []string{"main", "origin/main", "master", "origin/master"} {
				cmd = exec.Command("git", "-C", root, "rev-list", "--count", base+"..HEAD")
				out, err = cmd.Output()
				if err == nil {
					return strings.TrimSpace(string(out)) != "0"
				}
			}
			// 找不到任何 base 分支——放行
			return true
		}
	}

	// main/master 上、无 HeadCommit 且无未 commit 改动
	return false
}

// checkImplement 跑（v0.25 advisory）auto-compile + assertion-check hook，把结果
// 记到 checklog，并校验代码改动确实存在。两个 hook 现已非阻塞——只发 advisory
// 提醒、永不 FAIL——所以这里剩下的唯一硬失败是「task 起算无代码改动」（task
// 语义，而非 tech-stack 检查）。下面的 compilePassed/assertPassed 分支保留作
// defense-in-depth，防未来 hook 回归重新引入 FAIL。
func checkImplement(root string, state *TaskState) (*ExecuteResult, error) {
	taskRef := ""
	if state != nil {
		taskRef = state.TaskRef
	}

	// 1. 编译与断言检查（阶段 D：内嵌 hook 已删除）。原先是 hard fail（脚本失败
	// 即阻断 task-implement）；阶段 D 删除内嵌 hook 后没有任何工具真的跑过编译/断言，
	// 只能由 agent 自检、由 acceptance 判据兜底。因此条目保留 advisory 形状与文案
	// （trace/scoring 仍能看到「本轮可编译性/断言强度未被工具验证」），但 Checked
	// 必须为 false：Passed:true 表示「检查跑过且通过」，Checked:false 才是「没跑」。
	// 这不是失败，也不是证据——Checked:true 会让它与真跑过的 deterministic 证据
	// 混为一谈（证据虚高，code-review 2026-11）。
	//
	// Source 显式标成 agent-claim：SourceForCheck 默认把这两个 check 归
	// deterministic（历史上它们确实是 hook 实跑），阶段 D 之后这个默认值失真；
	// 显式来源优先于默认值，evidence 分桶不会再把它算成 deterministic 证据。
	compileEntry := &checklog.Entry{
		Check:   checklog.CheckAutoCompile,
		Passed:  true,
		Checked: false,
		TaskRef: taskRef,
		Level:   checklog.LevelWarn,
		Source:  checklog.EvidenceAgentClaim,
		Detail:  "advisory: 未执行内嵌编译检查（原先 hard fail；阶段 D 移除内嵌 hook 后由 agent 自检/acceptance 兜底）",
	}
	recordAudit(root, compileEntry)

	assertEntry := &checklog.Entry{
		Check:   checklog.CheckAssertion,
		Passed:  true,
		Checked: false,
		TaskRef: taskRef,
		Level:   checklog.LevelWarn,
		Source:  checklog.EvidenceAgentClaim,
		Detail:  "advisory: 未执行内嵌断言检查（原先 hard fail；阶段 D 移除内嵌 hook 后由 agent 自检/acceptance 兜底）",
	}
	recordAudit(root, assertEntry)

	// 3. 校验确有代码改动（不仅是预编译的 base）。
	if !hasCodeChanges(root, state) {
		return &ExecuteResult{
			GateID:  GateImplement,
			Passed:  false,
			Message: "no code changes detected - build passed but no files modified",
		}, nil
	}

	// 3.2 goal 契约（task-goal-contract）：启动时钉了 goal.md 就必须还是同一份。
	// 改 goal 等于改判据——悄悄扩大/缩小范围是最便宜的自欺，故直接阻断；没钉
	// 契约的老任务/自由文本 goal 只记 advisory（向后兼容）。
	if state != nil && state.Kind != "generic" {
		if block := checkGoalContract(root, state); block != nil {
			return block, nil
		}
	}

	return &ExecuteResult{
		GateID:  GateImplement,
		Passed:  true,
		Message: "code changes present (compile/assertion advisory via hooks)",
	}, nil
}

// getDisableWorkActivity 返回本 task 是否禁用 work-activity / read-before-edit 检查。方案5: per-task Overrides (forge task override) take
// 优先于进程级 FORGE_WORK_ACTIVITY env——某 task 逃生不会泄漏到同 shell 的其他
// task。env 留作 CI/测试 fallback。
func getDisableWorkActivity(state *TaskState) bool {
	return escapeDisabled(state, escapeWorkActivity, envWorkActivity)
}

// isLastGate 返回给定 gate ID 是否是流水线的最后一个 gate。最后一个 gate
// （task-complete）之后无工作阶段，故跳过工作活动检查——没有可「花时间」的内容。
func isLastGate(gateID string) bool {
	gates := DefaultGates()
	return len(gates) > 0 && gates[len(gates)-1].ID == gateID
}

// behaviorSurfacePrefixes 是改变用户可见行为、而文档守卫看不到（README/
// homepage/插件文档里的行为描述）的仓库路径。按精确文件或目录前缀匹配。
var behaviorSurfacePrefixes = []string{
	"internal/cli/init.go",
	"internal/cli/sync.go",
	"internal/cli/uninstall.go",
	"internal/protocol/",
	"internal/registry/",
	"internal/forgedata/",
	"internal/projectroot/",
}

// behaviorSurfaceHits 返回触及用户可见行为面（behaviorSurfacePrefixes）的
// 改动文件，供 task-complete 文档 advisory 使用。无命中返回 nil。
func behaviorSurfaceHits(changed []string) []string {
	var out []string
	for _, f := range changed {
		for _, p := range behaviorSurfacePrefixes {
			if f == p || strings.HasPrefix(f, p) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// goalContractBlockedDecl 是 goal 契约每条拒绝文案共用的声明。
//
// 兼容承诺第二节第 1 条要求新增阻断的拒绝文案必须写明「首发即 blocked」并指向承诺文档
// （这处阻断从引入的第一天起就是硬阻断，没有以 advisory 形态发布过，所以不是预告版本）。
// 三处拒绝文案都带上它，避免各写一遍、以后改漏。
const goalContractBlockedDecl = "（该门禁首发即 blocked，依据见 docs/design/compat-commitments.md 第二节）"

// goalContractEscapeHint 只用在确实接受豁免的两处拒绝（契约被改动、读不到）上。
// 「契约路径不合法」不接受豁免，不能带这段——照着它去设置豁免只会被同一句话再拒绝一次。
// 措辞要同时贴合两种情形：文件被改，和文件被删或移走——后者谈不上「保留改过的目标」。
const goalContractEscapeHint = "；目标确实是有意改动的，用 `forge task override --ref <任务> --goal-contract disable --reason \"<原因>\"` 豁免" +
	"（必须写理由；理由进审计记录和交付单；证据强度封顶为 Weak，重证据任务按证据缩放豁免）"

// checkGoalContract 校验任务启动时钉住的 goal 契约没有被改过（task-goal-contract）。
//
// 只比对原始字节的 sha256：五段完整性在 task start 时已由 change.LoadGoal 校验，
// 这里再做一次解析只会多一个失败面。文件读不到按 BLOCKED 处理——"看不到契约"
// 不能当成"没有契约"放行（契约文件被删也是改判据）。
//
// 任务可以用 per-task override 豁免这一项（GoalContractOverridden）。豁免只在确实要拒绝时
// 才生效并记一条逃生舱记录——没有出问题的任务不会留下逃生舱痕迹。
func checkGoalContract(root string, state *TaskState) *ExecuteResult {
	if state == nil {
		return nil
	}
	if state.GoalContract == nil {
		entry := &checklog.Entry{
			Check:   checklog.CheckGoalContract,
			Passed:  false,
			Checked: true,
			TaskRef: state.TaskRef,
			Level:   checklog.LevelAdvisory,
			Detail:  "advisory: 本任务没有 goal 契约（task start 未带 --change/--goal-file）——目标三段不在 git 里，评审只能靠标题猜意图",
		}
		recordAudit(root, entry)
		fmt.Fprintf(os.Stderr, "%s\n", entry.Detail)
		return nil
	}

	abs := filepath.Join(root, filepath.FromSlash(state.GoalContract.Path))
	// 状态文件里的路径是启动时校验过的相对路径；但 state 可以被历史版本/手改写坏，
	// 读之前再守一次：路径化简后不得落在仓库外。只看路径字符串，不解析符号链接——
	// 启动后把契约文件换成指向仓外的链接，这里拦不住（读到的内容只用来算哈希、显示前缀）。
	if clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(state.GoalContract.Path))); filepath.IsAbs(state.GoalContract.Path) ||
		clean == ".." || strings.HasPrefix(clean, "../") {
		// 路径不合法说明任务状态被改坏了，不是目标被修订：出口是重开任务，这一处没有豁免。
		return blockGoalContract(root, state, fmt.Sprintf("goal 契约路径不合法：%q（必须是仓库内相对路径）——重开任务重新钉契约；这一处没有豁免", state.GoalContract.Path)+goalContractBlockedDecl)
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		// 契约文件被删也是改判据。豁免同样适用：一次豁免说的是「这个任务的契约变更我认可」，
		// 与文件是被改了还是被删了无关。
		return decideGoalContract(root, state, "goal 契约读不到："+state.GoalContract.Path+"（"+err.Error()+"）",
			fmt.Sprintf("goal 契约读不到：%s（%v）——契约文件被删也算改判据；还原文件或重开任务", state.GoalContract.Path, err),
			shortHash(state.GoalContract.SHA256), "读不到")
	}
	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	if got != state.GoalContract.SHA256 {
		return decideGoalContract(root, state, "goal 契约在任务启动后被修改："+state.GoalContract.Path,
			fmt.Sprintf("goal 契约在任务启动后被修改：%s（启动时 %s…，现在 %s…）——改 goal 等于改判据；还原 goal.md，或 forge task abort 后重开任务",
				state.GoalContract.Path, shortHash(state.GoalContract.SHA256), shortHash(got)),
			shortHash(state.GoalContract.SHA256), shortHash(got))
	}
	entry := &checklog.Entry{
		Check:   checklog.CheckGoalContract,
		Passed:  true,
		Checked: true,
		TaskRef: state.TaskRef,
		Level:   checklog.LevelPass,
		Detail:  "goal contract unchanged: " + state.GoalContract.Path,
	}
	recordAudit(root, entry)
	return nil
}

// decideGoalContract 是「契约已变动」的统一出口：任务豁免了这一项就记一条带理由的
// 逃生舱记录并放行，否则带上首发声明和豁免用法阻断。reason 是审计记录里对变动的描述，
// blockedMsg 是没有豁免时的拒绝正文（声明与豁免用法由这里追加）。
// now 是文件现在的哈希前缀；读不到时传「读不到」。
func decideGoalContract(root string, state *TaskState, reason, blockedMsg, pinned, now string) *ExecuteResult {
	if GoalContractOverridden(state.Overrides) {
		row := checklog.EscapeHatchEntry(EscapeGateGoalContract, checklog.EscapeReasonOverride, state.TaskRef,
			"escape-hatch: "+reason+"；理由："+strings.TrimSpace(state.Overrides.GoalContractReason)+"；启动时 "+pinned+"…，现在 "+now)
		row.TaskRef = state.TaskRef
		recordAudit(root, row)
		return nil
	}
	return blockGoalContract(root, state, blockedMsg+goalContractBlockedDecl+goalContractEscapeHint)
}

// blockGoalContract 落一条失败检查再返回 BLOCKED：与其它 check 一致，
// 失败也要进 checklog，否则证据里只看到「门禁没过」却看不到是哪条、
// 当时的契约哈希是什么——复盘只能猜。
// 拒绝文案由调用方负责带上 goalContractBlockedDecl（变动类的拒绝经 decideGoalContract，
// 路径不合法那一处自行追加）；这里不重复追加，以免已带声明的文案被追加两次。
func blockGoalContract(root string, state *TaskState, msg string) *ExecuteResult {
	recordAudit(root, &checklog.Entry{
		Check:   checklog.CheckGoalContract,
		Passed:  false,
		Checked: true,
		TaskRef: state.TaskRef,
		Level:   checklog.LevelWarn,
		Detail:  msg,
	})
	return &ExecuteResult{GateID: GateImplement, Passed: false, Message: msg}
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
