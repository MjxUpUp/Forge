package tasktypes

import (
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"
)

// TaskGate defines a lightweight task-level quality gate.
//
// TaskGate 定义轻量 task 级 quality gate。
type TaskGate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Auto        bool   `json:"auto"` // true = 由 hook 自动检查
}

// AcceptanceCriterion is an executable acceptance criterion (from the
// dev-workflow Plan's Run: <cmd>, Expected: <output>).
//
// Acceptance source tiers — the oracle-tier ladder (oracle-pipeline L1). A
// criterion's Source records WHERE its exam paper was authored, because the
// oracle's independence from the implementer is the top determinant of what
// a green run proves (an exam written by the examinee proves nothing, however
// real the execution). Ladder, strongest first:
//
//   - spec-extract: compiled out of a registered spec artifact (reviewable,
//     signable via the artifact chain's human tier) — the exam precedes the
//     answer and can be business-signed.
//   - start: registered at task start, before any code was written.
//   - conventions: auto-registered fallback from the project's conventions
//     profile (build/test/lint) when nothing else was registered — the
//     project's default exam, not the implementer's pick.
//   - manual: added after the task started (forge task accept) — post-hoc,
//     weakest tier: the implementer authored the exam after seeing the code.
//     Disclosed as-is on the delivery report; never silently relabeled.
//
// Empty Source = legacy state persisted before the tier existed; consumers
// treat it as start-tier (the only registration channel that existed then).
//
// Acceptance 来源层级——考卷层级制（oracle-pipeline L1）。Source 记录考卷在哪
// 写成：oracle 相对实现者的独立性决定「绿」证明了什么（考生自己出的卷子，
// 执行再真实也证明不了什么）。由强到弱：
//
//   - spec-extract：从已登记 spec 产物编译而来（可评审、可经产物链 human 档签
//     字）——考卷先于答案，且可被业务方签字。
//   - start：task start 时登记——写代码之前。
//   - conventions：无任何登记时从项目 conventions 档案自动登记的兜底套件
//     （build/test/lint）——项目的默认考卷，非实现者自选。
//   - manual：任务开工后补登（forge task accept）——事后补，最弱一层：实现者
//     看过代码之后才出的题。交付验收单如实披露该层级，绝不静默改标。
//
// 空 Source = 层级机制之前的存量 state；消费方按 start 层对待（彼时唯一的
// 登记通道就是 start）。
const (
	AcceptanceSourceSpecExtract = "spec-extract"
	AcceptanceSourceStart       = "start"
	AcceptanceSourceConventions = "conventions"
	AcceptanceSourceManual      = "manual"
)

// AcceptanceCriterion 是一条可执行的验收标准（来自 dev-workflow Plan 的
// "Run: <cmd>, Expected: <output>"）。持久化进 TaskState，使验收标准不随 plan 文本
// 消失；verify-acceptance 实跑 Run、比对 Expected，记 deterministic 证据——把 spec
// 变成不可伪造的验证，对冲 agent 自述「满足验收」的盲区。
type AcceptanceCriterion struct {
	Run      string `json:"run"`                // 实跑的命令（如 "go test ./..."）
	Expected string `json:"expected,omitempty"` // 期望输出的子串；空=只看退出码 0
	Passed   bool   `json:"passed,omitempty"`   // 上次 verify-acceptance 的结果
	Output   string `json:"output,omitempty"`   // 上次实跑的输出（截断），供排查
	// AcceptedHeadCommit is the HEAD snapshot when VerifyAcceptanceWithVerdicts actually ran
	// this criterion (state.go GetHeadCommit). forge_task_proof compares it ==
	// current HEAD to decide whether Passed is fresh.
	//
	// AcceptedHeadCommit 是 VerifyAcceptanceWithVerdicts 实跑该条时的 HEAD 快照（state.go GetHeadCommit）。
	// forge_task_proof 比对 == 当前 HEAD 判定 Passed 是否 fresh——避免 agent 读基于旧代码的过时
	// Passed 声明 done。空 = 未跑过 verify（老 state 兼容），proof 走 v1 重跑兜底。
	AcceptedHeadCommit string `json:"accepted_head_commit,omitempty"`
	// AcceptedBaseCommit + AcceptedChangeHash are the content-based freshness snapshot
	// (2026-08-25 gate-loophole fix): the freshness consumer (CheckAcceptanceFresh) used to
	// compare AcceptedHeadCommit == HEAD, but the protocol order is verify-acceptance → commit
	// → complete, and committing moves HEAD without changing source content — every --accept
	// task was penalized with a mandatory re-run ("基于旧代码（快照 a ≠ HEAD b）"). The new
	// snapshot binds the SOURCE CONTENT fingerprint (review.SourceChangesSince) anchored at the
	// task's HeadCommit: a content-preserving commit keeps the fingerprint (no stale
	// re-run), while any post-verify source edit flips it (still caught). Empty
	// AcceptedBaseCommit = legacy state (or HeadCommit unset/unresolvable at verify time) →
	// the consumer falls back to the old HEAD-equality check.
	//
	// AcceptedBaseCommit + AcceptedChangeHash 是基于内容的 freshness 快照（2026-08-25 门禁
	// 漏洞修复）：freshness 消费方（CheckAcceptanceFresh）原比对 AcceptedHeadCommit==HEAD，
	// 但协议顺序是 verify-acceptance → commit → complete，commit 移动 HEAD 却不改源码内容
	// ——每个带 --accept 的任务都被罚重跑一次（「基于旧代码（快照 a ≠ HEAD b）」）。新快照
	// 绑锚定在任务 HeadCommit 的源码内容指纹（review.SourceChangesSince）：不改内容的
	// commit 保持指纹不变（不再罚重跑），验收后的任何源码改动翻转指纹（照样检出）。
	// AcceptedBaseCommit 空 = 老 state（或 verify 时 HeadCommit 未设/不可达）→ 消费方回落
	// 旧的 HEAD 相等检查。
	AcceptedBaseCommit string `json:"accepted_base_commit,omitempty"`
	AcceptedChangeHash string `json:"accepted_change_hash,omitempty"`
	// Assertions is the optional v2 structured assertion set (spec-as-gate v2,
	// docs/design/leverage-points-landing.md L2). Empty = v1 semantics: the
	// criterion is judged by exit code + Expected substring only — byte-identical
	// behavior for existing states (compat: schema keys added, never removed).
	// Judging dispatch lives in taskpipeline; this batch persists the shape only.
	//
	// Assertions 是可选的 v2 结构化断言集（spec-as-gate v2，
	// docs/design/leverage-points-landing.md L2）。空 = v1 语义：仅按退出码 +
	// Expected 子串判定——存量 state 行为逐字节一致（compat：仅新增键，不删不改）。
	// 判定分派在 taskpipeline；本批只落数据形状。
	Assertions []Assertion `json:"assertions,omitempty"`
	// Source is the oracle tier of this criterion — where the exam paper was
	// authored (see the AcceptanceSource* ladder above). Stamped once at the
	// registration point and never rewritten: relabeling a post-hoc exam as a
	// pre-code one would launder the weakest tier into the strongest.
	//
	// Source 是本条验收标准的考卷层级——考卷在哪写成（见上方 AcceptanceSource*
	// 层级梯）。登记点一次盖章、绝不改写：把事后补登的卷子改标成先于代码的
	// 卷子，等于把最弱层洗成最强层。
	Source string `json:"source,omitempty"`
	// Traces lists the requirement IDs (REQ-n / NFR-n / INV-n) this criterion
	// verifies — declared by the `accept[REQ-3]:` prefix or trailing `#REQ-3`
	// tokens. Not part of the criterion's identity (MergeAcceptance's triple):
	// the same command tracing more IDs is still the same exam question.
	//
	// Traces 是本条验收所验证的需求 ID（REQ-n / NFR-n / INV-n）——由
	// `accept[REQ-3]:` 前缀或行尾 `#REQ-3` 标记声明。不进条目身份
	// （MergeAcceptance 的三元组）：同一命令多追溯几个 ID 仍是同一道题。
	Traces []string `json:"traces,omitempty"`
	// ExtractedTraces is the subset of Traces that registered artifacts declared at
	// the last extraction. Re-extraction replaces exactly this subset, so traces
	// added by hand (task accept / --accept) survive while traces deleted from the
	// spec go away.
	//
	// ExtractedTraces 是 Traces 中由已登记产物在上次提取时声明的那部分。重新提取只
	// 替换这一部分：手工补登（task accept / --accept）的追溯保留，从 spec 删掉的追溯消失。
	//
	// Known limit: provenance is per ID, not per source — an ID declared both by hand
	// and in the spec is removed when the spec drops it (coverage then reports it as
	// unverified, never falsely verified; re-run task accept to restore it).
	//
	// 已知局限：来源按 ID 记录、不按出处分开——同一 ID 既手工补登又由 spec 声明时，
	// spec 删掉它会一并移除（覆盖表随之报「未验证」，绝不误报已验证；重跑 task accept 即恢复）。
	ExtractedTraces []string `json:"extracted_traces,omitempty"`
	// FailHistory keeps the most recent failed runs of this criterion (newest
	// last, at most MaxAcceptanceFailHistory). Cleared when the criterion passes
	// and by a human `--reset-loop`. Feeds the same-cause recurrence verdict
	// (loop-contract B1-1): two consecutive failures with the same normalized
	// fingerprint but different ChangeHash mean code changed and the failure did
	// not.
	//
	// FailHistory 保留本条验收最近几次失败的实跑（新的在后，最多
	// MaxAcceptanceFailHistory 条）。验收通过即清空，人工 --reset-loop 也清空。
	// 供同因复发判定消费（loop 契约 B1-1）：相邻两次失败指纹相同、ChangeHash
	// 不同 = 改了代码、失败没变。
	FailHistory []AcceptanceFailure `json:"fail_history,omitempty"`
	// LastFailure is the transient failure record of the run that just happened
	// (never persisted): VerifyAcceptanceWithVerdicts fills it, MergeAcceptanceResults
	// appends it to the authoritative FailHistory. nil when the run passed.
	//
	// LastFailure 是刚发生这一次实跑的临时失败记录（不落盘）：VerifyAcceptanceWithVerdicts
	// 填写，MergeAcceptanceResults 把它并进权威盘上状态的 FailHistory。通过时为 nil。
	LastFailure *AcceptanceFailure `json:"-"`
}

// MaxAcceptanceFailHistory caps FailHistory per criterion.
//
// MaxAcceptanceFailHistory 是每条验收 FailHistory 的上限。
const MaxAcceptanceFailHistory = 5

// AcceptanceFailure is one failed run of an acceptance criterion.
//
// AcceptanceFailure 是验收标准的一次失败实跑。ChangeHash 在跑命令【之前】算
// （TaskFingerprint），与 AcceptedChangeHash（跑后算、供新鲜度比对）是两个字段；
// Changed 记当时任务改动文件的内容指纹（路径 → sha256 前 12 位，最多 50 条），
// 让死路记录能说出"动了哪些文件仍然失败"。
type AcceptanceFailure struct {
	At          time.Time         `json:"at"`
	ExitCode    int               `json:"exit_code"`
	Fingerprint string            `json:"fingerprint"`
	ChangeHash  string            `json:"change_hash,omitempty"`
	Changed     map[string]string `json:"changed,omitempty"`
}

// Assertion is one structured, mechanically checkable assertion within a v2
// acceptance criterion. First-wave types are stack-agnostic and deterministic:
// exit / contains / not-contains / file-changed / file-untouched. Regex is
// deliberately excluded (ReDoS + non-deterministic judging — opinion does not
// walk hard); coverage is deferred (stack-specific, awaits the conventions
// profile). The judgment dispatch arrives with the P1 batch; this shape batch
// only guarantees persistence round-trip and identity (see
// MergeAcceptanceResults' matching key).
//
// Assertion 是 v2 验收标准里的一条结构化、机械可判断言。首发类型栈无关且确定性：
// exit / contains / not-contains / file-changed / file-untouched。regex 刻意排除
// （ReDoS + 判定不可机械化——意见不走 hard）；coverage 暂缓（栈相关，待 conventions
// 档案接命令后评估）。判定分派随 P1 批次到达；本形状批只保证持久化 round-trip
// 与身份（见 MergeAcceptanceResults 的匹配键）。
type Assertion struct {
	Type     string `json:"type"`               // exit | contains | not-contains | file-changed | file-untouched
	Arg      string `json:"arg,omitempty"`      // 断言参数（glob / 锚点；exit 型为空）
	Expected string `json:"expected,omitempty"` // 期望值（contains 的子串 / exit 的期望输出片段）
	Negate   bool   `json:"negate,omitempty"`   // 取反判定（预留；首发类型自带反义型时不用）
}

// First-wave assertion type constants (spec-as-gate v2, leverage-points-landing.md
// L2). Bare string literals drift; these are the single spelling source for the
// five stack-agnostic deterministic types. Regex stays deliberately excluded
// (ReDoS + non-deterministic judging — opinion does not walk hard).
//
// 首发断言类型常量（spec-as-gate v2，leverage-points-landing.md L2）。裸字符串
// 字面量会漂移；这里是五种栈无关确定性类型的唯一拼写源。regex 维持刻意排除
// （ReDoS + 判定不可机械化——意见不走 hard）。
const (
	AssertionTypeExit          = "exit"
	AssertionTypeContains      = "contains"
	AssertionTypeNotContains   = "not-contains"
	AssertionTypeFileChanged   = "file-changed"
	AssertionTypeFileUntouched = "file-untouched"
)

// ValidAssertionType reports whether t is one of the first-wave assertion types.
//
// ValidAssertionType 报告 t 是否为首发断言类型之一。
func ValidAssertionType(t string) bool {
	switch t {
	case AssertionTypeExit, AssertionTypeContains, AssertionTypeNotContains,
		AssertionTypeFileChanged, AssertionTypeFileUntouched:
		return true
	}
	return false
}

// AssertionTypeNeedsRun reports whether the assertion type consumes the command
// execution (exit code / output). file-changed / file-untouched judge the task
// diff instead and can live on a Run-less criterion.
//
// AssertionTypeNeedsRun 报告该断言类型是否消费命令执行（退出码/输出）。
// file-changed / file-untouched 判定的是任务 diff，可挂在无 Run 的条目上。
func AssertionTypeNeedsRun(t string) bool {
	return t == AssertionTypeExit || t == AssertionTypeContains || t == AssertionTypeNotContains
}

// ExternalOrigin is the external work source of a task (an issue-tracker issue).
// forge_task_start --from_issue parses the URL and fills it in, extending a
// task's origin from the branch to an external issue.
//
// ExternalOrigin 是 task 的外部工作来源（issue tracker issue）。forge_task_start --from_issue
// 解析 URL 填充，把 task 的 origin 从 branch 扩展到外部 issue——两层解耦的关键：spawn 式编排器
// （Symphony 类）拉起 agent run 时，task 天然关联到外部 issue，不靠 branch 推断。
type ExternalOrigin struct {
	Tracker    string `json:"tracker,omitempty"`    // linear | github | ""（URL 解析推断）
	IssueID    string `json:"issue_id,omitempty"`   // tracker 内部稳定 ID（若可解析）
	Identifier string `json:"identifier,omitempty"` // 人类可读 key（ABC-123 / org/repo#123）
	URL        string `json:"url,omitempty"`
}

// Decision is a confirmed technical/product decision (corresponding to the
// Decisions section of the cross-tool-context AI_CONTEXT.md, promoted to a
// structured field).
//
// Decision 是一条已确认的技术/产品决策（对应 cross-tool-context AI_CONTEXT.md 的
// Decisions 节，升格为结构化字段）。持久化进 TaskState，使决策不随会话压缩丢失、跨工具
// 可见——任何接手方 resume 即知「已经决定了什么、不要再推翻」。
type Decision struct {
	ID        string    `json:"id"`      // 稳定标识，供 resolve/引用
	Content   string    `json:"content"` // 决策内容
	DecidedAt time.Time `json:"decided_at"`
	By        string    `json:"by,omitempty"`        // 确认方（工具/人，如 [pi]/[claude-code]/人）
	Affects   []string  `json:"affects,omitempty"`   // 影响的文件/模块
	Rationale string    `json:"rationale,omitempty"` // 为什么这么决定（HANDOFF 纪律：写"为什么"不只写"是什么"）
	// Kind classifies the decision: "" = an ordinary confirmed decision;
	// DecisionKindDeadEnd = a rejected approach (Content = the approach,
	// Rationale = the failure evidence) — the task's dead-end memory
	// (loop-contract B1-4). Rendered in its own section and never listed as a
	// confirmed decision.
	//
	// Kind 是决策类别：空 = 普通已确认决策；DecisionKindDeadEnd = 已证伪方案
	// （Content 写方案，Rationale 写失败证据）——任务的死路记忆（loop 契约 B1-4）。
	// 单独成节渲染，不列入已确认决策。
	Kind string `json:"kind,omitempty"`
}

// DecisionKindDeadEnd marks a Decision as a rejected approach.
//
// DecisionKindDeadEnd 把一条 Decision 标为已证伪方案。
const DecisionKindDeadEnd = "dead-end"

// IsDeadEnd reports whether the decision records a rejected approach.
//
// IsDeadEnd 报告该决策是否记录的是已证伪方案。
func (d Decision) IsDeadEnd() bool { return d.Kind == DecisionKindDeadEnd }

// Blocker is an impediment (corresponding to the known-issues/blockers of
// HANDOFF).
//
// Blocker 是一项阻塞（对应 HANDOFF 的「已知问题/阻塞」）。Status 驱动工作流：
// open → resolved（已解决）/ wontfix（放弃解决）。
type Blocker struct {
	ID         string    `json:"id"`
	Content    string    `json:"content"`
	RaisedAt   time.Time `json:"raised_at"`
	Status     string    `json:"status"`               // open | resolved | wontfix
	Resolution string    `json:"resolution,omitempty"` // 解决方式（resolved/wontfix 时填）
	By         string    `json:"by,omitempty"`
}

// Finding is a problem/risk discovered by some tool (corresponding to the
// Findings section of AI_CONTEXT.md).
//
// Finding 是某工具发现的问题/风险（对应 AI_CONTEXT.md 的 Findings 节）。带 Source 来源
// 工具，让跨工具协作时「谁发现的」可见——避免重复发现、便于回溯证据。
type Finding struct {
	ID       string    `json:"id"`
	Content  string    `json:"content"`
	Source   string    `json:"source"`             // 来源工具 [pi]/[claude-code]/[opencode]…
	Evidence string    `json:"evidence,omitempty"` // 证据（文件:行 / 命令输出）
	Severity string    `json:"severity,omitempty"` // "" | critical | important | minor——doc-review 的 critical 未决会阻断 doc gate；空（旧 findings）永不阻断
	Status   string    `json:"status"`             // open | fixed | wontfix
	RaisedAt time.Time `json:"raised_at"`
	// Tag 是发现的类别打标（可选，枚举 FindingTags）：doc-review 评审打回时打标，
	// `forge task finding --stats` 按 Tag×Round 聚合——「同类打回 ≥3 次升 L1 规则」
	// 的进化判据（output-readability-gates-v2.md P1-B）从人工记忆变为机器计数。
	// 空 = 未打标（旧 findings 与不打标的调用不受影响，永不参与枚举校验）。
	Tag string `json:"tag,omitempty"`
	// Round is the review cycle the finding was raised in (len(ReviewRounds)+1 at
	// raise time — 1 before the first review pass, 2 after it, …).
	//
	// Round 是发现提出时所在的审查轮次（提出时的 len(ReviewRounds)+1——首次 review
	// pass 前为 1，其后为 2……）。ChangeHash 是提出时的源码内容指纹
	//（review.SourceChangesSince(HEAD)，与 review-pass 绑定同一算法）。两者使
	// 评审稳定性核心指标可从任务状态计算：「ChangeHash 未变却在第 N 轮首次出现的
	// finding」= 前轮抽样漏过的问题——2026-08 证据：一周会话转录里 7 起确证的
	// 后轮新发现 episode，forge 记录里全不可见，正因 finding 不带轮次/快照上下文。
	// 零值 = 字段引入前的旧 finding 或非 git 环境（fail-open，不阻断记录）。
	Round      int    `json:"round,omitempty"`
	ChangeHash string `json:"change_hash,omitempty"`
}

// FindingTags is the closed enum for Finding.Tag, aligned with doc-review's
// cheat-pattern table (padding/conclusion-dodging/template-speak/false-precision/
// disclaimer-stacking/evidence-free-claim) plus style for micro-style findings.
// Closed enum, not open string: the evolution rule ("same tag rejected ≥3 times
// → promote to L1") counts across tasks, and an open vocabulary would fragment
// counts into near-duplicates that never reach the threshold.
//
// FindingTags 是 Finding.Tag 的封闭枚举，对齐 doc-review 作弊速查表六类
// 加微观文风一类。封闭枚举而非开放字符串：进化判据（同 Tag ≥3 次 → 升
// L1）跨任务计数，开放词表会把计数碎成永远到不了阈值的近重复。
var FindingTags = []string{
	"padding",
	"conclusion",
	"template",
	"false-precision",
	"disclaimer",
	"evidence",
	"style",
}

// IsValidFindingTag reports whether s is a member of FindingTags.
//
// IsValidFindingTag 报告 s 是否为 FindingTags 合法成员（空串按未打标处理，
// 由调用方决定放行与否——打标本身可选）。
func IsValidFindingTag(s string) bool {
	for _, t := range FindingTags {
		if t == s {
			return true
		}
	}
	return false
}

// Artifact is a reference to a task-related artifact (file / command output /
// url / doc).
//
// Artifact 是任务的相关产物引用（文件/命令输出/url/文档）。仅索引不门禁——让接手方知道
// 「这个任务产出了什么、改了哪些关键文件」。
type Artifact struct {
	Path string `json:"path"` // 文件路径 / url
	Kind string `json:"kind"` // file | cmd-output | url | doc
	Note string `json:"note,omitempty"`
}

// Assignment status values (Assignment.Status). A compressed A2A Task lifecycle: the full A2A set is
// submitted/working/input-required/completed/failed/canceled; Forge collapses submitted→offered,
// working→claimed, completed→delivered, keeping input-required/failed/canceled intact because they
// carry distinct handoff semantics (worker回抛 / 做失败 / 派发撤回).
//
// 分派状态值（Assignment.Status）。压缩版 A2A Task lifecycle：完整 A2A 是
// submitted/working/input-required/completed/failed/canceled；Forge 把 submitted→offered、
// working→claimed、completed→delivered，保留 input-required/failed/canceled 因其承载不同接续语义。
const (
	AssignOffered       = `offered`
	AssignClaimed       = `claimed`
	AssignInputRequired = `input-required`
	AssignDelivered     = `delivered`
	AssignFailed        = `failed`
	AssignCanceled      = `canceled`
)

// Assignment carries a task's delegation to one agent plus its full collaboration lifecycle (a Forge-simplified A2A Task lifecycle).
//
// Assignment 承载任务向某 agent 的分派 + 完整协作生命周期（A2A Task lifecycle 的 Forge 简化版）。
// 单值指针强制「一任务一 owner」——多 agent 协作拆成多个 task（靠 ParentTaskRef 指同一编排任务），
// 而非一个 task 多 assignee。nil = 普通未分派任务，完全向后兼容（零行为变化）。
//
// Status is the collaboration dimension (who works on it, which handoff phase); task gates are the
// quality dimension (implement/verify/complete). delivered ≠ complete — a delivered task whose gates
// are not all passed is a legitimate intermediate state. This layering decouples handoff from QA.
// Status 是协作维度（谁在做、协作到哪阶段）；task gate 是质量维度（implement/verify/complete）。
// delivered ≠ complete——交付了但门禁未全过是合法中间态。此分层让「交付」与「质量验收」解耦。
type Assignment struct {
	Agent          string     `json:"agent"`                // ∈ agentsignals 已知集（写入校验，未知即拒）
	Role           string     `json:"role,omitempty"`       // frontend/backend/orchestrator（可选）
	Status         string     `json:"status"`               // Assign* 枚举之一
	OfferedBy      string     `json:"offered_by,omitempty"` // 派发的编排器 agent
	OfferedAt      *time.Time `json:"offered_at,omitempty"` // 派发时间（TTL 基准；*time.Time 因 encoding/json 的 omitempty 对 time.Time 不生效）
	ClaimedAt      *time.Time `json:"claimed_at,omitempty"`
	QuestionAt     *time.Time `json:"question_at,omitempty"` // 进入 input-required 的时刻；IsInputReqStale 基线之一——claim→立即回抛时与 ClaimedAt 等价（canonical 卡问题仍标僵尸），claim 久后近期才回抛则不再误判
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
	LastQuestion   string     `json:"last_question,omitempty"`   // input-required 时的回抛内容
	FailReason     string     `json:"fail_reason,omitempty"`     // failed 时的原因；Reopen() 也复用此字段记「交付后重开理由」——双用途但语义不冲突：Fail 是终态、禁止 Reopen，故同一字段在不同状态分支下不会被两种含义同时读到
	CancelReason   string     `json:"cancel_reason,omitempty"`   // canceled 时的原因
	NotifiedAt     *time.Time `json:"notified_at,omitempty"`     // 已停写：SessionStart 待认领推送随按需拉取方案下线（2026-10）；字段保留使新旧二进制读写同一份 task json 互不破坏
	AbandonedCount int        `json:"abandoned_count,omitempty"` // claimed 超 TTL 回收次数（僵尸信号）
	AbandonedAt    *time.Time `json:"abandoned_at,omitempty"`    // 最近一次回收时间
	// AutoDelivered marks that the delivered terminal was set by MarkComplete's
	// auto-reconcile, not by a human `forge task deliver`.
	//
	// AutoDelivered 标记 delivered 终态由 MarkComplete 的自动回收设置，而非人工 forge task
	// deliver——区分「管线完成、状态机回收分派」与「刻意手动交付」的审计痕迹。Reopen 时清零
	// （镜像 DeliveredAt 的清零），使重开→再交付的循环如实重记。
	AutoDelivered bool `json:"auto_delivered,omitempty"`
}

// 分派状态转换错误。用哨兵值（非 fmt.Errorf 内联），使调用方能精确匹配（如 mine 在 TOCTOU 竞态后
// 静默跳过 ErrClaimNotOffered）。
var (
	ErrAssignmentEmptyAgent = errors.New(`assignment: assignee agent must not be empty`)
	ErrAssignmentExists     = errors.New(`assignment: task already has an assignment (use reassign to change owner)`)
	ErrNoAssignment         = errors.New(`assignment: task has no assignment`)
	ErrClaimWrongAgent      = errors.New(`assignment: claim agent does not match the offered assignee`)
	ErrClaimNotOffered      = errors.New(`assignment: can only claim an offered task`)
	ErrDeliverNotClaimed    = errors.New(`assignment: can only deliver a claimed task`)
	ErrQuestionNotClaimed   = errors.New(`assignment: can only raise a question on a claimed task`)
	ErrAnswerNotInputReq    = errors.New(`assignment: can only answer a task awaiting input (input-required)`)
	ErrFailNotClaimed       = errors.New(`assignment: can only fail a claimed task`)
	ErrCancelTerminal       = errors.New(`assignment: can only cancel a non-terminal task (offered/claimed/input-required)`)
	ErrReopenNotDelivered   = errors.New(`assignment: can only reopen a delivered task`)
	ErrAbandonNotClaimed    = errors.New(`assignment: can only abandon a claimed task`)
)

// SessionLink is the anchoring of a task to an agent session (one item of
// multi-way anchoring).
//
// SessionLink 是 task 与一个 agent session 的锚定（多向锚定的一项）。task 默认只记创建方
// session；接手方（跨会话/跨工具）通过 forge task attach 追加，形成 N 个 session 共同推进
// 一个 task 的双向锚定——任意接手方 resume 即知「谁参与过、用什么工具」。
type SessionLink struct {
	SessionID string    `json:"session_id"`
	Tool      string    `json:"tool,omitempty"` // 该 session 所属工具（pi/claude-code/opencode…）
	JoinedAt  time.Time `json:"joined_at"`
	// Imported marks this link as a "ghost session" carried in by a cross-machine
	// task import.
	//
	// Imported 标记本链接是跨机器 task import 带入的「幽灵 session」——它记录的是源机器上谁参与过本
	// task，仅用于溯源/看板显示（SessionTools 仍计入它），但不代表本机 session 已锚定。故 attach 路径
	// （HasSession/AddSession）忽略 Imported 链接：本机 session 的锚定永远独立于幽灵记录，不会被它
	// 误判为「已锚定」而跳过，也不会与它去重而吞掉本机链接。
	// Imported marks this link as a "ghost session" carried in by a cross-machine task import — it records
	// who participated on the SOURCE machine and is for provenance/dashboard display only (SessionTools
	// still counts it), NOT a signal that the local session is anchored. So the attach path (HasSession/
	// AddSession) ignores Imported links: a local session's anchoring is always independent of the ghost
	// record, never short-circuited as "already attached" nor deduped away by it.
	Imported bool `json:"imported,omitempty"`
}

// TaskState tracks the state of a single task pipeline.
//
// TaskState 追踪单个 task pipeline 的状态。
// 存于 DataDir/tasks/{sanitized-ref}.json。
type TaskState struct {
	TaskRef string `json:"task_ref"`
	// LastReviewer 是最近一次 review pass 记录的评审者 id；源码变更后的复审必须是
	// 同一个 code-review 评审者承接（连续性）；换人须显式 rotate 并留痕。
	LastReviewer string `json:"last_reviewer,omitempty"`
	// Reviewers 是参与过复审的 reviewer id 集合：同一 id 不能给自己复审（
	// 只记 LastReviewer 会被 alice→bob→alice 交替绕过）。
	Reviewers []string `json:"reviewers,omitempty"`
	// ReviewScore 是 review pass 时评审者给出的 0-100 分（--score）；只做记录，
	// 不参与门禁判定（门禁只看 ReviewPassed 与快照一致性）。
	ReviewScore *int             `json:"review_score,omitempty"`
	Branch      string           `json:"branch"`
	Source      string           `json:"source"` // explicit | branch
	Summary     string           `json:"summary"`
	CurrentGate string           `json:"current_gate"`
	History     []TaskGateResult `json:"history"`
	StartedAt   time.Time        `json:"started_at"`
	CompletedAt *time.Time       `json:"completed_at,omitempty"`
	// Evidence 是任务的完成事实清单（判据/红先绿/评审轮次/逃生次数/未验证面）。
	// 2.3 起这是唯一的完成证据形状；此前的 score 兼容字段已删除（见 drop-score-2）。
	Evidence       *TaskEvidence  `json:"evidence,omitempty"`
	Checkpoints    []Checkpoint   `json:"checkpoints,omitempty"`
	RolledBackTo   string         `json:"rolled_back_to,omitempty"`
	HeadCommit     string         `json:"head_commit,omitempty"`     // 用于 duplicate detection
	SessionID      string         `json:"session_id,omitempty"`      // 创建本 task 的 agent session
	ExternalOrigin ExternalOrigin `json:"external_origin,omitempty"` // 外部 issue 来源（--from_issue 解析）；空=本地 branch 推断 origin
	ReviewPassed   bool           `json:"review_passed,omitempty"`   // code-review-gate 通过标记；task-complete 门禁的硬前置
	// Integrity: HMAC signature over the canonical JSON, written by SaveTaskState
	// and verified on load (state-integrity-signing). integrityBroken is the runtime
	// flag set when a present signature fails.
	//
	// Integrity：对 canonical JSON 的 HMAC 签名，SaveTaskState 写入、加载时验签
	//（state-integrity-signing）。integrityBroken 是签名存在且验签失败时置的运行
	// 时标记——永不落盘，满足门禁类的消费方拒采信 broken 状态上的字段。
	Integrity       *StateIntegrity `json:"integrity,omitempty"`
	integrityBroken bool            `json:"-"`
	ResumeStale     bool            `json:"resume_stale,omitempty"` // 历史字段：旧版 binary 与 seed 写入的 task-scoped「刚压缩过」标志；仍参与 state 合并/种子兼容，但 resume 流程不再读写。
	// ReviewedHeadCommit/ReviewedChangeHash bind the code snapshot at review-pass
	// time — the key to the review-fix-recheck loop.
	//
	// ReviewedHeadCommit/ReviewedChangeHash 绑定 review pass 时的代码快照——审查-修复-复审闭环的关键。
	// review pass 时记 (HEAD, SourceChangesSince(HEAD))；task-complete 门禁重算 SourceChangesSince(ReviewedHeadCommit)
	// 比对 ReviewedChangeHash，不一致说明审查后改了码，强制复审（不再靠 agent 自律重审）。详见 executor.go。
	// commit-then-review 流（E2E 真实序列：先 commit 再 review，审查时工作区干净）→ ReviewedChangeHash 为空，
	// 故「基线已设」判据用 ReviewedHeadCommit != ""，不能用 hash 空/非空。
	ReviewedHeadCommit string `json:"reviewed_head_commit,omitempty"`
	ReviewedChangeHash string `json:"reviewed_change_hash,omitempty"`

	// ReviewRounds is the append-only history of every review pass (one entry per
	// `forge review pass`), making the review-rework loop measurable:
	// len(ReviewRounds) = review pass count, and together with the failed
	// task-complete entries in History it reconstructs how many rework rounds a task
	// went through.
	//
	// ReviewRounds 是每次 review pass 的只追加历史（每次 `forge review pass` 一条），
	// 让审查-返工循环可度量：len(ReviewRounds) = review pass 次数，配合 History 里
	// task-complete 失败条目可还原任务经历了几轮返工。最后一条与
	// ReviewedHeadCommit/ReviewedChangeHash 重复（那两字段仍是快照校验的真相源；
	// 本列表只加历史，对门禁零行为变化）。
	ReviewRounds []ReviewRound `json:"review_rounds,omitempty"`

	// Agents binds a role (code-review, implement, ...) to the sub-agent id that
	// filled it. Review continuity reads it: once code-review is bound, later
	// review passes must reuse that id (rotate explicitly with --rotate-reviewer).
	//
	// Agents 把角色（code-review/implement…）绑定到执行它的子 agent id。评审连续性
	// 据此要求后续轮次复用同一 id（换人必须显式 --rotate-reviewer）。
	Agents map[string]string `json:"agents,omitempty"`

	// RedAttempts records the red-before-green evidence: each `task start
	// --accept-red` command is executed once at task start and its exit code is
	// kept. `task complete` requires every red run to have failed at start and its
	// matching green criterion to pass now — the only mechanically checkable form
	// of "tests first" that does not guess git history.
	//
	// RedAttempts 记录「先红后绿」证据：`task start --accept-red` 的每条命令在开工时
	// 实跑一次并保留退出码。`task complete` 要求每条红命令开工时确实失败、且同一 Run
	// 的绿判据现在通过——这是不猜 git 历史、又能机械核对的「测试先行」。
	RedAttempts []RedAttempt `json:"red_attempts,omitempty"`
	// AllowGreen marks an explicit --allow-green waiver (a red claim that already
	// passed at start, e.g. a regression fix that is already covered).
	AllowGreen bool `json:"allow_green,omitempty"`
	// RedFirstWaived 记下「行为类改动但显式不做先失败证明」的理由（task start
	// --red-first-waived "<原因>"）。空 = 未豁免：task complete 要求行为类任务必须
	// 有红判据。豁免必须带理由——无理由的豁免等于把门禁关掉。
	//
	// RedFirstWaived records an explicit, reasoned waiver of the red-first
	// declaration requirement for behavior-changing tasks.
	RedFirstWaived string `json:"red_first_waived,omitempty"`
	// AllowEmptyCriteria 记下「带 --change 启动但零判据」的显式例外（F1 留痕）。
	AllowEmptyCriteria bool `json:"allow_empty_criteria,omitempty"`

	// Implementer 是登记任务时显式声明的实现者 id（--agent）。评审独立性只能靠
	// 「实现者 ≠ 评审者」来验证；没记录时 report 会写「未记录实现者（独立性未验证）」。
	Implementer string `json:"implementer,omitempty"`

	// DesignPhases is the design phase inferred by inferDesignPhases at the
	// task-verify gate.
	//
	// DesignPhases 是 inferDesignPhases 在 task-verify gate 推断出的设计阶段。
	// 由 task-verify gate（executor.go ExecuteTaskGate）调 inferDesignPhases(taskChangedFiles)
	// 填充并 SaveTaskState 持久化，零摩擦：不要求用户声明。review 子 agent 据此加载对应
	// design-artifact-standards 的 references/phase-X.md checklist（该 skill 2026-09 曾拆入
	// plugins/forge-design，2026-10 收回核心 skills/）。空 = 无匹配设计产物，回落到通用 review-checklist.md。
	DesignPhases []DesignPhase         `json:"design_phases,omitempty"`
	Acceptance   []AcceptanceCriterion `json:"acceptance,omitempty"` // 验收标准（dev-workflow Plan 的 Run+Expected），verify-acceptance 实跑回扣
	// 三段工件之 intent/checklist 段（vNext P3，设计 M5 边界物体分层）。第三段
	// invariants 不设独立存储：`forge task start --invariant` 在声明期校验（必须
	// 是可执行命令，叙述性约束被显式拒绝并指引降级）后直接落入 Acceptance——
	// 机器对账/freshness/complete pre-flight 全复用既有验收机制，无双写漂移面。
	// intent 段 append-only：没有覆写入口，轮次重写（Anthropic rot）在结构上不可
	// 发生；checklist 段勾选即进度（断点存活），task-complete 硬门禁查全勾。
	IntentLog []IntentEntry   `json:"intent_log,omitempty"` // 意图注记（why/追加式，永不覆写）
	Checklist []ChecklistItem `json:"checklist,omitempty"`  // 操作对账单（勾选式；完成前须全勾）
	// AcceptanceForeign marks that the acceptance Run commands entered this
	// TaskState from an untrusted source (task import bundle / .forge migrate of
	// repo-committed state).
	//
	// AcceptanceForeign 标记验收 Run 命令来自不可信源（task import bundle / repo 提交状态经
	// .forge migrate 提升）——绝非本机用户 flag 亲手输入。Run 命令是可执行字符串，执行外来
	// 作者的命令即任意命令执行，故 verify-acceptance 拒绝直接跑：须用户审阅命令清单并显式
	// 受信（--trust-foreign）后才执行；首次受信运行会清掉本标记（之后的重跑即本机验证证据）。
	AcceptanceForeign bool `json:"acceptance_foreign,omitempty"`
	// PlanScope is the planned-changed-files allowlist declared before a task starts
	// (globs, repo-relative forward-slash paths).
	//
	// PlanScope 是任务开工前声明的「计划改动文件」白名单（glob，repo-relative 正斜杠路径）。
	// 对应「打算改哪些文件」的规划前置——把它变成可度量契约。advisory：实改文件（TaskChangedFiles）
	// 与之的差集记 scope-drift 供 review，不阻塞。变更影响分析召回率仅 ~44%，故 scope 当 prediction
	// 而非 contract，drift 是常态信号。task start --scope 声明，task scope add 中途迭代追加（分层定位）。
	PlanScope []string `json:"plan_scope,omitempty"`
	// PlanScopeSource marks where PlanScope came from: "" = declared by hand
	// (--scope / task scope add), "design" = parsed from the registered design
	// artifact's touch-point section. scope-drift labels drift against a
	// design-sourced scope as "方案外改动".
	//
	// PlanScopeSource 标记 PlanScope 的来源："" = 手工声明（--scope / task scope
	// add），"design" = 从已登记 design 产物的触点一节解析。来源为 design 时
	// scope-drift 把漂移标为「方案外改动」。
	PlanScopeSource string `json:"plan_scope_source,omitempty"`
	// DesignTier is the task's design-tier decision (none/mini/full); nil on
	// tasks that never went through tier routing.
	//
	// DesignTier 是任务的方案档位判定（none/mini/full）；未经分档路由的任务为 nil。
	DesignTier *DesignTierDecision `json:"design_tier,omitempty"`

	// SpecArtifacts is the L6 artifact-contract layer's reference side: stage →
	// verifiable pointer (DataDir-relative path + content hash) into specs/<ref>/.
	//
	// SpecArtifacts 是 L6 产物契约层的引用侧（multi-task-concurrency §9）：阶段 → 可
	// 验证指针（DataDir 相对路径 + 内容哈希），指向 specs/<ref>/。内容归【文件】所有
	//（不变式 I5：拥有介质唯一）；本 map 只负责指向与漂移检测（ArtifactCurrentHash）。
	// AcceptanceCriterion 仍是门禁权威——产物是叙事上下文，绝不是完成信号。刻意不
	// 叫 Artifacts：TaskState 已有 Artifacts []Artifact（关联产物的弱引用清单，语
	// 义是"相关但不门禁"），两者是不同概念。
	SpecArtifacts map[string]ArtifactRef `json:"spec_artifacts,omitempty"`

	// Overrides holds the per-task escape-hatch settings (plan-5 anti-leak): they
	// take precedence over the global env FORGE_WORK_ACTIVITY/FORGE_TEST_COVERAGE.
	//
	// Overrides 承载 per-task 逃生舱设置（方案5 防泄漏）：优先于全局 env
	// FORGE_WORK_ACTIVITY/FORGE_TEST_COVERAGE。一个任务逃生不污染同 shell 的其他任务。
	// 用了验证类逃生舱 → CheckEscapeHatch → Strength cap Weak（2026-08 起证据缩放：
	// ratio>=0.85 且 det>=20 豁免——见 checklog.EscapeDowngradedStrength）；work-activity
	//（节奏门禁）永不 cap。由 `forge task override` 设置。
	Overrides TaskOverrides `json:"overrides,omitempty"`

	// Continuity source of truth: promotes
	// plan/decisions/next-steps/blockers/cross-tool-findings/artifacts from
	// in-session transient state (agent context, lost on compaction) and
	// discipline-reliant markdown (HANDOFF.md/AI_CONTEXT.md) into structured
	// first-class fields of the task.
	//
	// 接续真相源（continuity）：把 plan/决策/下一步/阻塞/跨工具发现/产物从会话内临时状态
	// （agent 上下文，压缩即丢）和靠纪律的 markdown（HANDOFF.md/AI_CONTEXT.md）升格为 task 的
	// 结构化一等公民字段。任何新会话冷启动 forge task resume 即拉回，同机跨工具/跨人基于同一份
	// 记录接续。对应 session-continuity HANDOFF + cross-tool-context AI_CONTEXT 的信息结构，
	// 但持久化进用户级 DataDir/tasks/<ref>.json 而非靠 agent 自觉读写 md。边界：用户级 state
	// 不随仓库走——跨机器接续需要显式的 export/import 载体（尚未建）。
	Kind       string `json:"kind,omitempty"`        // "" | "code" = 走 2 道门禁（默认，向后兼容）；"generic" = 不走门禁，承载调研/设计/纯接续任务
	OriginTool string `json:"origin_tool,omitempty"` // 声明式发起工具（pi/claude-code/opencode/codex/cursor…）；区别于 SessionRecord.AgentType 的目录探测弱信号
	Goal       string `json:"goal,omitempty"`        // 目标叙述（可多行；比 Summary 一行标题更丰富，是"为什么做"）
	// GoalContract pins the goal.md this task was started against (task-goal-contract).
	//
	// GoalContract 钉住任务启动时所依据的 goal.md（task-goal-contract）：Path 是
	// 仓库相对路径，SHA256 是启动时的内容哈希。implement 门禁重算哈希——启动后
	// 改 goal 等于改判据，必须重开任务（或还原文件），不能悄悄扩大/缩小范围。
	// nil = 老任务或 --goal 自由文本启动（无契约，门禁只记 advisory）。
	GoalContract *GoalContract `json:"goal_contract,omitempty"`
	Plan         string        `json:"plan,omitempty"`          // 计划正文（markdown；--plan file 读入或直接传文本）
	SessionLinks []SessionLink `json:"session_links,omitempty"` // 参与本 task 的全部 session 锚定（含创建方），多向锚定——支持 pi 起、claude-code 接的跨工具/跨会话接续
	Decisions    []Decision    `json:"decisions,omitempty"`     // 已确认决策（AI_CONTEXT.md 的 Decisions 节升格）
	NextSteps    []string      `json:"next_steps,omitempty"`    // 下一步（HANDOFF 的"下一步"升格）
	Blockers     []Blocker     `json:"blockers,omitempty"`      // 阻塞项（HANDOFF 的"已知问题/阻塞"升格）
	Findings     []Finding     `json:"findings,omitempty"`      // 跨工具发现的问题（AI_CONTEXT.md 的 Findings 节升格，带来源工具）
	// RegressionTests maps finding ID → the regression test that proves its fix
	// (oracle-pipeline L4: the RED half is testified by the finding itself, the
	// GREEN half by this in-task changed _test.go; "none:<reason>" is the
	// audited no-testable-form escape recorded by forge task regression).
	// Consumed by `forge task finding --resolve` as a hard pre-condition —
	// a fixed-without-regression finding WILL come back wearing another hat.
	//
	// RegressionTests 映射 finding ID → 证明其修复的回归测试（oracle-pipeline
	// L4：修前红由 finding 本身作证，修后绿由这条任务窗口内的 _test.go 作证；
	// "none:<理由>" 是 forge task regression 登记的审计化无可测形态逃生）。
	// `forge task finding --resolve` 的硬前置消费——没有回归的 fixed 必然换顶
	// 帽子复发。
	RegressionTests map[string]string `json:"regression_tests,omitempty"`
	Artifacts       []Artifact        `json:"artifacts,omitempty"`       // 相关产物（文件/命令输出/url，关联但不门禁）
	ParentTaskRef   string            `json:"parent_task_ref,omitempty"` // 子任务指向父 task ref（subtask 拆解）
	DependsOn       []string          `json:"depends_on,omitempty"`      // 依赖的前序 task ref（任务间依赖）
	Assignment      *Assignment       `json:"assignment,omitempty"`      // 任务分派（owner agent + 协作生命周期状态）；nil = 普通未分派任务，零行为变化
	// DocReview is the L2 re-check evidence of the output→re-check loop
	// (docgate.go). nil on pre-doc-gate tasks.
	//
	// DocReview 是输出→回检循环的 L2 回检证据（docgate.go）。doc gate 之前的
	// 任务为 nil——零行为变化；仅当任务确实变更了 markdown 产物时，门禁才把
	// nil 视为「未回检」。DocReviewHistory 保留历史轮次（循环的可观测价值在于
	// 收敛趋势：两轮之间 Critical 不降即异常信号）——由 CLI 写入方截断。
	DocReview        *DocReview  `json:"doc_review,omitempty"`
	DocReviewHistory []DocReview `json:"doc_review_history,omitempty"`
	// Lease is the cross-machine node claim (sync-convergence.md §4): advisory in v1
	// (personal profile), fencing-monotonic so merges always pick the newest claim.
	// nil on pre-multi-machine tasks.
	//
	// Lease 是跨机器节点认领（sync-convergence.md §4）：v1 为 advisory（个人档），
	// fencing 单调使合并恒取最新认领。多机器前的任务为 nil——零行为变化。
	Lease *Lease `json:"lease,omitempty"`

	// TTL is the per-task zombie-window override (design §3/§9 --ttl).
	//
	// TTL 是 per-task 僵尸窗口覆盖（设计 §3/§9 --ttl）。> 0 时仅对本任务覆盖全局
	// Offered/Claimed/InputReq 僵尸常量：短时效分派更快被标失联（或长跑任务给更多余量），而不改
	// 所有其他任务共享的窗口。零值——不带 --ttl 启动的默认——回落全局常量：完全向后兼容，无需迁移。
	// health.effectiveTTL 是读取侧。
	TTL time.Duration `json:"ttl,omitempty"`

	// PlanFirstAdvisoryFired marks that the plan-first advisory (task-implement, "无方案记录")
	// already fired once for this task. 2026-08 usage evidence: the identical advisory re-fired
	// up to 3 times per task (30 identical entries across 8 tasks) — one nudge per task is
	// enough; repeats are pure noise. Persisted in task state so the once-per-task guarantee
	// survives across `forge task implement` invocations (each reloads state from disk).
	//
	// PlanFirstAdvisoryFired 标记 plan-first advisory（task-implement，「无方案记录」）已为
	// 本任务发过一次。2026-08 usage 证据：同一 advisory 在单任务上最多重复 3 次（8 个任务
	// 30 条全同文案）——每任务提示一次足够，重复纯噪音。持久化在 task state 里，使
	// 每任务一次的保证跨 `forge task implement` 调用存活（每次都从磁盘重载 state）。
	PlanFirstAdvisoryFired bool `json:"plan_first_advisory_fired,omitempty"`

	// ArtifactAdvisoryFired marks that the artifact-chain advisory aggregate
	// (task-implement, missing chain stages, artifact-chain-workflow.md §2)
	// already fired once — same once-per-task noise discipline as
	// PlanFirstAdvisoryFired. Blocking tiers (rubric/human/hard) re-check every
	// gate run; only the advisory aggregate is throttled.
	//
	// ArtifactAdvisoryFired 标记产物链 advisory 汇总（task-implement，链节点缺失，
	// artifact-chain-workflow.md §2）已为 本任务发过一次——与 PlanFirstAdvisoryFired
	// 同款每任务一次的噪音纪律。阻断档（rubric/human/hard）每次 gate 都重查；
	// 只有 advisory 汇总被节流。
	ArtifactAdvisoryFired bool `json:"artifact_advisory_fired,omitempty"`

	// ArtifactApprovals holds the human-tier approvals of chain stage artifacts
	// (artifact-chain-workflow.md §2): stage → approval. The approval signs the
	// content hash at approval time; drift voids it (complete pre-flight §5
	// deletes entries whose Hash no longer matches the file).
	//
	// ArtifactApprovals 承载链 stage 产物的 human 档审批（artifact-chain-workflow.md
	// §2）：stage → 审批。审批签的是审批时刻的内容哈希；漂移即作废（complete
	// pre-flight §5 删除哈希不再匹配文件的条目）。
	ArtifactApprovals map[string]ArtifactApproval `json:"artifact_approvals,omitempty"`

	// RepairRounds counts review-pass cycles that ran while open findings
	// existed (loop-back edge review→implement, artifact-chain-workflow.md
	// 「回边语义」节). When it reaches the schema edge's max_rounds with open
	// findings remaining, the loop is exhausted → complete is blocked and the
	// task escalates to a human.
	//
	// RepairRounds 统计「带已知问题的复核通过」次数（回边 review→implement，
	// artifact-chain-workflow.md「回边语义」节）。达到 schema 回边 max_rounds 且
	// 仍有 open findings → 回环耗尽 → complete 被拦、任务升级人工。
	RepairRounds int `json:"repair_rounds,omitempty"`

	// ResolvedPrints holds content fingerprints of findings that were resolved
	// (normalized content sha256[0:16]). A NEW finding whose fingerprint is in
	// this set is a REVIVAL — the same issue came back after being declared
	// fixed — which immediately exhausts the loop (progress: fingerprint).
	//
	// ResolvedPrints 存放已解决 finding 的内容指纹（规范化内容 sha256[0:16]）。
	// 新登记 finding 的指纹命中本集 = 复活——同一问题在宣称修复后回来了——立即
	// 回环耗尽（progress: fingerprint）。
	ResolvedPrints []string `json:"resolved_prints,omitempty"`

	// LoopExhausted is set when the review→implement repair loop can no longer
	// converge machine-side: round budget spent, or a resolved finding revived.
	// It blocks task-complete (escalate to a human); only a human reset
	// (`forge task finding --reset-loop`) or task abort clears it. nil = 循环
	// 未耗尽。
	//
	// LoopExhausted 标记审查回环机器侧已无法收敛：轮次预算耗尽，或已解决 finding
	// 复活。阻断 task-complete（升级人工）；仅人工重置（forge task finding
	// --reset-loop）或 abort 可清除。nil = 循环未耗尽。
	LoopExhausted *LoopExhaustion `json:"loop_exhausted,omitempty"`

	// LoopResetRound is the review cycle from which a human reset
	// (`forge task finding --reset-loop`) restarts the loop budget: an open
	// finding's loop age counts from max(Finding.Round, LoopResetRound), so a
	// reset grants a full fresh budget instead of re-exhausting on the next
	// pre-flight. 0 = never reset. LoopResetAt records when; later loop-contract
	// counters (docs/plans/loop-contract-2026-10-proposal.md B1) window from it.
	// Machine-local: it is a position in ReviewRounds, and sync merges
	// ReviewRounds but not these fields (local wins, like LoopExhausted) — after
	// merging another machine's rounds the budget may re-exhaust early, and a
	// remote reset does not propagate. Both err on the strict side, never a leak.
	//
	// LoopResetRound 是人工重置（forge task finding --reset-loop）后回环预算的起算
	// 轮：open finding 的轮龄从 max(Finding.Round, LoopResetRound) 起算——重置
	// 发放一份完整新预算，而不是下一次 pre-flight 立刻再耗尽。0 = 从未重置。
	// LoopResetAt 记重置时刻；loop 契约后续的计数窗口（B1）以它为起点。
	// 仅本机有效：它是 ReviewRounds 的位置，而同步会合并 ReviewRounds、不合并这
	// 两个字段（与 LoopExhausted 同为本地为准）——并入他机轮次后预算可能提前耗尽，
	// 他机的重置也不会传过来。两种偏差都偏严，不会漏放。
	LoopResetRound int        `json:"loop_reset_round,omitempty"`
	LoopResetAt    *time.Time `json:"loop_reset_at,omitempty"`

	// ReportedFindings is the set of advisory finding fingerprints already shown to
	// the agent by this task's verify scans (see advisory_dedup.go): cheat-scan
	// fingerprints are two-part (ruleID|file:line); unused-scan fingerprints are
	// THREE-part (ruleID|file:line|symbol).
	//
	// ReportedFindings 是本任务 verify 扫描已向 agent 报告过的 advisory finding 指纹集
	//（见 advisory_dedup.go）：cheat-scan 指纹两段（规则ID|文件：行）；unused-scan
	// 指纹三段（规则ID|文件：行|符号）——符号是 finding 的身份本体，同行重命名/换
	// 定义不应被旧指纹误抑制。修复后 verify 重试会重扫同一 diff，否则会逐字重发
	// 相同 finding（2026-08 证据：Translate(method) 8 次、comment-only-fix=2 同任务
	// 5 次）。消失的 finding 与真正的新 finding（指纹不同）仍正常报告。
	ReportedFindings []string `json:"reported_findings,omitempty"`

	// CrossRepoImpact is the task's cross-repo impact declaration (multi-repo
	// workspace, docs/design/multi-repo-workspace.md): when the task's repo belongs
	// to a multi-repo workspace, task-verify requires an explicit declaration.
	//
	// CrossRepoImpact 是任务的跨仓影响声明（多仓 workspace，见
	// docs/design/multi-repo-workspace.md）：任务所属 repo 属于多仓 workspace 时，
	// task-verify 要求显式声明——单仓改动也必须声明 "none"（声明强迫显式思考，
	// 规则即代码模式）。nil = 从未声明（workspace 前的存量任务
	// 一律如此）——非多仓 workspace 成员零行为变化（门禁整体跳过）。由
	// `forge task impact` 写入。
	CrossRepoImpact *CrossRepoImpact `json:"cross_repo_impact,omitempty"`
}

// CrossRepoImpact.Level 的合法取值。
const (
	// CrossRepoNone: the change is confined to this repo (explicit "no impact").
	//
	// CrossRepoNone：改动限定在本仓（显式「无影响」）。
	CrossRepoNone = `none`
	// CrossRepoMulti: the change affects other repos of the workspace (Repos lists
	// the affected project keys).
	//
	// CrossRepoMulti：改动波及 workspace 内其他仓（Repos 列受影响的项目 key）。
	CrossRepoMulti = `multi`
)

// CrossRepoImpact records the task's cross-repo impact declaration.
//
// CrossRepoImpact 记录任务的跨仓影响声明。Level 取 none|multi；Repos 携带受
// 影响的项目 key（仅 multi；none 下忽略）；Note 是供 review 的自由文本；
// DeclaredAt 是声明时刻（新旧由读取方判断，门禁不管）。
type CrossRepoImpact struct {
	Level      string    `json:"level"` // none | multi（见 CrossRepoNone/CrossRepoMulti）
	Repos      []string  `json:"repos,omitempty"`
	Note       string    `json:"note,omitempty"`
	DeclaredAt time.Time `json:"declared_at"`
}

// TaskGateResult records the result of a single task gate.
//
// TaskGateResult 记录单道 task gate 的结果。
type TaskGateResult struct {
	Gate        string    `json:"gate"`
	Passed      bool      `json:"passed"`
	CompletedAt time.Time `json:"completed_at"`
	HeadCommit  string    `json:"head_commit,omitempty"` // gate 通过时的 git HEAD
	// Silent marks a result recorded by the hook path (`forge task gate
	// --silent`, the Stop hook's advisory task-verify) rather than by the
	// agent running the gate. The loop verdict's gate-repeat-blocked rule skips
	// these: the Stop hook fires every turn, so counting its BLOCKED rows would
	// escalate a task the agent never tried to push (loop-contract B1-2).
	//
	// Silent 标记该结果来自 hook 路径（`forge task gate --silent`，Stop hook 的
	// advisory task-verify）而不是 agent 主动跑门禁。循环判词的
	// gate-repeat-blocked 规则跳过它们：Stop hook 每轮都跑，计入其 BLOCKED 行会
	// 把 agent 从未推过的门判成升级（loop 契约 B1-2）。
	Silent bool `json:"silent,omitempty"`
}

// RedAttempt is one red-before-green probe taken at `task start --accept-red`.
//
// RedAttempt 是 `task start --accept-red` 在开工时做的一次「红」探测。
type RedAttempt struct {
	Run    string `json:"run"`
	Exit   int    `json:"exit"`
	Output string `json:"output,omitempty"`
	Head   string `json:"head,omitempty"`
	At     string `json:"at,omitempty"`
	// NoTestRan 非空表示这条命令失败了但没有跑到测试，值是原因（例如
	// "Node 找不到测试文件"）。它在截断前的完整输出上判定；Output 只保留前
	// 300 字节，不足以做这个判断。
	NoTestRan string `json:"no_test_ran,omitempty"`
	// TestRanJudged 为 true 表示登记这条记录时已经按完整输出判断过「有没有跑到测试」，
	// 结论记在 NoTestRan 里（空串即「跑到了测试」）。这样的记录在完成时不再重新判断：
	// 重新判断只能看到截断后的输出，可能把一条跑到了测试的记录误判成没有跑到。
	// 为 false 的是本字段出现之前登记的旧记录，只能退回看已保存的输出。
	TestRanJudged bool `json:"test_ran_judged,omitempty"`
}

// ReviewRound records one `forge review pass` event (the reviewed snapshot +
// when).
//
// ReviewRound 记录一次 `forge review pass` 事件（审过的快照 + 时间）。
type ReviewRound struct {
	HeadCommit string    `json:"head_commit,omitempty"`
	ChangeHash string    `json:"change_hash,omitempty"`
	ReviewedAt time.Time `json:"reviewed_at"`
	// Reviewer / OpenFindings / ClosedFindings / CriteriaReviewed / OpenIDs carry
	// the continuity ledger: who reviewed this round, how many findings were open
	// and closed, how many criteria the reviewer claimed to have checked, and the
	// still-open finding ids the next round must carry forward.
	//
	// Reviewer/OpenFindings/ClosedFindings/CriteriaReviewed/OpenIDs 是评审连续性的
	// 账本：谁审的、本轮未闭合/已关闭几条、认领核对了多少条判据、以及下一轮必须
	// 承接的未闭合 id。它们只做记录与收敛校验，不参与分数计算。
	Reviewer         string   `json:"reviewer,omitempty"`
	RotatedFrom      string   `json:"rotated_from,omitempty"`
	OpenFindings     int      `json:"open_findings,omitempty"`
	ClosedFindings   int      `json:"closed_findings,omitempty"`
	CriteriaReviewed *int     `json:"criteria_reviewed,omitempty"`
	OpenIDs          []string `json:"open_ids,omitempty"`
	// Note is the optional reviewer conclusion text from `forge review pass --note`
	// (audit trail: what the reviewer concluded, not just that they stamped).
	//
	// Note 是 `forge review pass --note` 的可选审查结论文本（审计留痕：不只记「盖过
	// 章」，还记 reviewer 的结论）。
	Note string `json:"note,omitempty"`
}

// IsComplete returns true when all task gates have passed.
//
// IsComplete 在所有 task gate 通过时返回 true。
func (s *TaskState) IsComplete() bool {
	if len(s.History) == 0 {
		return false
	}
	gates := DefaultGates()
	for _, g := range gates {
		if !s.GatePassed(g.ID) {
			return false
		}
	}
	return true
}

// NextGate returns the next incomplete gate in the sequence, or an empty string
// when all are complete.
//
// NextGate 返回序列中下一道未完成 gate，全部完成返回空串。
func (s *TaskState) NextGate() string {
	gates := DefaultGates()
	for _, g := range gates {
		if !s.GatePassed(g.ID) {
			return g.ID
		}
	}
	return ""
}

// EvidenceSealed reports whether the task's completion evidence is sealed: every pipeline gate has passed (or, for gate-less generic tasks, the task is completed).
//
// EvidenceSealed 报告任务的完成证据是否已封印：全部门禁通过（generic 任务无门禁，以
// CompletedAt 为准）。封印点是 task-complete 门禁通过那一刻而非 `forge task complete`
// 成功那一刻——两者之间可能隔着 doc-gate 卡住的两天，期间落到任务名下的行（异会话
// 的 hazard 拦截、重复 verify 自述）不属于完成声明的证据
// （docs/design/harness-fixes-a-g-2026-09.md E，乙机 fix/env-hermetic-registry 实录）。
func (s *TaskState) EvidenceSealed() bool {
	if s == nil {
		return false
	}
	if s.CompletedAt != nil {
		return true
	}
	if s.IsGeneric() {
		return false
	}
	return s.IsComplete()
}

// SealedAt returns the evidence-seal instant: the task-complete gate's pass time; CompletedAt for generic tasks; zero while unsealed.
//
// SealedAt 返回证据封印时刻：task-complete 门禁的通过时间；generic 任务取 CompletedAt；
// 未封印返回零值。结论的事实读取用它作时间上界（checklog.ForTaskUntil）。
// CompletedAt 晚于门禁时间时仍取门禁时间——那才是
// 「完成声明」成立的时刻。
func (s *TaskState) SealedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	if !s.IsGeneric() {
		for _, r := range s.History {
			if r.Gate == GateComplete && r.Passed {
				return r.CompletedAt
			}
		}
	}
	if s.CompletedAt != nil {
		return *s.CompletedAt
	}
	return time.Time{}
}

// MarkComplete records the task completion time. It also reconciles the assignment state
// machine with the task pipeline (dogfood 2026-08-18 脱节修复): a task can finish its gates
// without anyone running claim/deliver, leaving the assignment suspended at offered — mine
// then renders a COMPLETED task as 待认领 forever and the zombie scan flags it after 7d. So
// completion auto-reclaims an in-flight assignment (offered/claimed/input-required) to
// delivered, stamping DeliveredAt and AutoDelivered (the audit trail for "not a human
// deliver"). Terminal states (delivered/failed/canceled) and unassigned tasks are no-ops.
// Placing the reconcile HERE (not in the CLI) covers both complete paths — runTaskCompleteAt
// and completeGenericTask — plus any future caller, keeping the CLI a thin shell.
//
// MarkComplete 记录 task 完成时间。同时把分派状态机与任务管线 reconcile（dogfood 2026-08-18
// 脱节修复）：任务可能走完门禁却无人执行 claim/deliver，分派悬置在 offered——mine 会把已完成
// 任务永久渲染成待认领，僵尸扫描 7 天后误报。故完成时把在途分派（offered/claimed/
// input-required）自动回收为 delivered，记 DeliveredAt 与 AutoDelivered（「非人工 deliver」的
// 审计痕迹）。终态（delivered/failed/canceled）与无分派任务为 no-op。reconcile 放在此处
// （而非 CLI）使两条完成路径——runTaskCompleteAt 与 completeGenericTask——及任何未来调用方
// 都被覆盖，CLI 保持薄表层。
func (s *TaskState) MarkComplete() {
	now := time.Now()
	s.CompletedAt = &now
	s.CurrentGate = ""
	if s.Assignment != nil {
		switch s.Assignment.Status {
		case AssignOffered, AssignClaimed, AssignInputRequired:
			s.Assignment.Status = AssignDelivered
			s.Assignment.DeliveredAt = &now
			s.Assignment.AutoDelivered = true
			// 从 input-required 回收绕过 Answer()——清掉待答问题文本，避免读者看到陈旧的
			// 「当前问题」（镜像 Answer 的清理）。
			s.Assignment.LastQuestion = ``
		}
	}
}

// IsDelivered reports whether this task's output is available to dependents —
// the unblock signal for DependsOn.
//
// IsDelivered 报告本 task 的产出是否对依赖方可用——DependsOn 的放行信号。有分派的 task 的交付只看
// Assignment 状态：deliver 置 Status==delivered，reopen/fail/cancel 撤销。刻意不对分派 task 查
// IsComplete——它跨 reopen 仍 true（gate 历史保留），若用它会在「已过门禁的 task 因 bug 被 reopen」后
// 错误放行依赖方。无分派的 task（普通/generic）只有完成信号，故 IsComplete 即其交付。缺失/已 abort
// 的 task 根本不被 load，故调用方不会对它们调此方法。
func (s *TaskState) IsDelivered() bool {
	if s.Assignment != nil {
		return s.Assignment.Status == AssignDelivered
	}
	return s.IsComplete()
}

// AddDependency appends refs to DependsOn with dedup + cycle detection, all-or-nothing.
//
// AddDependency 把 refs 追加进 DependsOn，去重 + 环检测，all-or-nothing：校验通过的 ref 先攒在局部
// slice，全部通过后才提交到 s.DependsOn，故批次中途的环错误不碰 s.DependsOn（调用方无需操心部分写入）。
// lookup 把 ref 解析成 TaskState，使环检测能遍历依赖链而 types.go 不反向依赖存储层（调用方注入
// LoadTaskState）。若某 ref 的传递依赖最终指回本 task 则拒绝——环会让环上每个 task 死锁。自引用
// （ref == 本 task）同样拒绝。去重同时查既有 DependsOn 与本批次（故 --depends-on A --depends-on A 折叠）。
//
// 跨仓 ref（key:ref，见 depref.go）：本方法原样存储、按通用规则处理——去重是精确串匹配，环 DFS
// 只展开 lookup 返回的节点。生产 CLI 的 lookup（cli/task.go 的 task start）刻意对 key:ref 返回
// nil，使环检测保持在本仓内（本仓环照旧拒绝）、绝不跨仓遍历——实时跨仓 DFS 需要跨 DataDir 的
// 全局图锁，设计明确推迟这份复杂度：跨仓环改由 `forge workspace doctor` 周期检出（dep-cycle
// finding）。key:ref 的成员资格/存在性校验同样在那个 CLI 调用点（fail-open），不在此处——
// AddDependency 保持存储无关。注意裸串自引用检查看不到 `<本仓key>:<本ref>`（两串不等）；该形态由
// CLI 校验拒绝。
//
// 并发契约：环检测的 lookup 遍历「其他」task 的 DependsOn，而 MutateTaskState 只串行化「单个」task 的
// load→mutate→save——故本方法不自行加跨任务锁。当前唯一生产调用方（cli/task.go 的 task start）作用于一
// 个全新构建、无并发的 state，今天安全。任何未来在 MutateTaskState 锁内调用本方法的调用方，须自行保证
// lookup 反映一个静止的依赖图（跨 lookup 涉及的所有 task 串行），否则并发 AddDependency 可能在 DFS 进行
// 中加边，使 visited-set BFS 漏判一个短暂存在的环。需要并发安全的图变更应改走 per-task 锁遍历。
func (s *TaskState) AddDependency(refs []string, lookup func(string) *TaskState) error {
	added := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref == `` {
			continue
		}
		if ref == s.TaskRef {
			return fmt.Errorf(`dependency cycle: %s 不能依赖自身`, s.TaskRef)
		}
		dup := false
		for _, d := range s.DependsOn {
			if d == ref {
				dup = true
				break
			}
		}
		if !dup {
			for _, d := range added {
				if d == ref {
					dup = true
					break
				}
			}
		}
		if dup {
			continue
		}
		if createsCycle(s.TaskRef, ref, lookup) {
			return fmt.Errorf(`dependency cycle: %s→%s 将引入环（环上每个 task 互相等待，死锁）`, s.TaskRef, ref)
		}
		added = append(added, ref)
	}
	s.DependsOn = append(s.DependsOn, added...)
	return nil
}

// createsCycle 报告从 start 出发沿 DependsOn 链（经 lookup）是否会到达 self——即 start 传递依赖
// self，故 self→start 会闭合环。DFS + visited 集合既防预存环也限查找范围。
func createsCycle(self, start string, lookup func(string) *TaskState) bool {
	visited := map[string]bool{}
	stack := []string{start}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == self {
			return true
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if t := lookup(cur); t != nil {
			stack = append(stack, t.DependsOn...)
		}
	}
	return false
}

// MarkReviewPassed records that this task has run code-review-gate and passed,
// binding the code snapshot at review time (headCommit, changeHash).
//
// MarkReviewPassed 记录本 task 已跑过 code-review-gate 且通过，
// task, 并绑定审查时的代码快照 (headCommit, changeHash)。它是 task-complete 门禁的硬前置
// (see executor.go)——确保提交前子 agent 审查真的跑过；快照让 task-complete 能强制「审查后改码必复审」。
// headCommit 为空 → 跳过快照检查（老 state 兼容 / 测试用），仅保留 ReviewPassed 硬前置语义。
func (s *TaskState) MarkReviewPassed(headCommit, changeHash string) {
	s.MarkReviewPassedWithNote(headCommit, changeHash, "")
}

// MarkReviewPassedWithNote is MarkReviewPassed plus the optional reviewer
// conclusion text (`forge review pass --note`) recorded on the appended
// ReviewRound.
//
// MarkReviewPassedWithNote 在 MarkReviewPassed 之上把可选审查结论文本
// （`forge review pass --note`）记到追加的 ReviewRound 上——审计留痕不只记「盖过
// 章」，还记 reviewer 的结论。
func (s *TaskState) MarkReviewPassedWithNote(headCommit, changeHash, note string) {
	s.MarkReviewPassedWithRound(headCommit, changeHash, note, ReviewRound{})
}

// MarkReviewPassedWithRound is MarkReviewPassedWithNote with a pre-filled round
// (reviewer, findings ledger, criteria reviewed) — the continuity record.
//
// MarkReviewPassedWithRound 是带预填轮次字段的版本（评审者、未闭合/已关闭项、
// 认领判据数）——评审连续性的账本。
func (s *TaskState) MarkReviewPassedWithRound(headCommit, changeHash, note string, r ReviewRound) {
	s.ReviewPassed = true
	s.ReviewedHeadCommit = headCommit
	s.ReviewedChangeHash = changeHash
	r.HeadCommit = headCommit
	r.ChangeHash = changeHash
	r.ReviewedAt = time.Now()
	r.Note = note
	s.ReviewRounds = append(s.ReviewRounds, r)
}

// ReworkRounds derives the review-rework loop counts from recorded history:
// reviewPasses = number of `forge review pass` events, completeRejections =
// failed task-complete gate attempts (each forced re-review / blocked complete
// is one rework round).
//
// ReworkRounds 从已记录的历史推导审查-返工循环计数：reviewPasses = `forge review pass`
// 次数，completeRejections = task-complete 失败次数（每次强制复审/被拒 complete 算一轮
// 返工）。纯推导，不新增状态。
func (s *TaskState) ReworkRounds() (reviewPasses, completeRejections int) {
	reviewPasses = len(s.ReviewRounds)
	for _, h := range s.History {
		if h.Gate == GateComplete && !h.Passed {
			completeRejections++
		}
	}
	return reviewPasses, completeRejections
}

// RecordGateResult appends a gate result and advances CurrentGate.
//
// RecordGateResult 添加 gate 结果并推进 CurrentGate。
// 若该 gate 已通过则为 no-op（防止 stop hook 重复 verify 产生重复 history 条目）。
// 先前失败的 gate 可重试，会新增一条 entry。
func (s *TaskState) RecordGateResult(gateID string, passed bool, headCommit string) {
	s.RecordGateResultFrom(gateID, passed, headCommit, false)
}

// RecordGateResultFrom is RecordGateResult with the Silent provenance flag
// (true = recorded by the hook path, see TaskGateResult.Silent).
//
// RecordGateResultFrom 是带 Silent 来源标记的 RecordGateResult（true = hook 路径
// 记录，见 TaskGateResult.Silent）。
func (s *TaskState) RecordGateResultFrom(gateID string, passed bool, headCommit string, silent bool) {
	// Skip if this gate already passed — prevents stop-hook from repeatedly verifying the same gate and producing 25x duplicate entries.
	// 本 gate 已通过则跳过——防止 stop hook 反复 verify 同一 gate 产生 25 倍重复
	// 条目。
	if passed && s.GatePassed(gateID) {
		return
	}

	s.History = append(s.History, TaskGateResult{
		Gate:        gateID,
		Passed:      passed,
		CompletedAt: time.Now(),
		HeadCommit:  headCommit,
		Silent:      silent,
	})
	if passed {
		s.CurrentGate = s.NextGate()
	} else {
		s.CurrentGate = gateID
	}
}

// gatePassed 检查指定 gate 是否通过。
// GatePassed reports whether the named gate has a passing result.
//
// GatePassed 报告指定 gate 是否已有通过结果。
func (s *TaskState) GatePassed(gateID string) bool {
	for _, r := range s.History {
		if r.Gate == gateID && r.Passed {
			return true
		}
	}
	return false
}

// CompletedGates returns the list of passed gate IDs.
//
// CompletedGates 返回已通过 gate ID 列表。
func (s *TaskState) CompletedGates() []string {
	var result []string
	for _, g := range DefaultGates() {
		if s.GatePassed(g.ID) {
			result = append(result, g.ID)
		}
	}
	return result
}

// HasAcceptance reports whether the task has any persisted acceptance criterion.
//
// HasAcceptance 报告 task 是否有任何持久化验收标准。
func (s *TaskState) HasAcceptance() bool {
	return len(s.Acceptance) > 0
}

// AllAcceptancePassed reports whether every acceptance criterion has
// Passed=true.
//
// AllAcceptancePassed 报告是否所有 acceptance criterion 都 Passed=true。
// Empty acceptance returns true (nothing to reconcile). task-verify 据此决定是否提醒回扣。
func (s *TaskState) AllAcceptancePassed() bool {
	for i := range s.Acceptance {
		if !s.Acceptance[i].Passed {
			return false
		}
	}
	return true
}

// --- 接续真相源（continuity）方法 ---

// TaskKindGeneric 是 generic kind 的常量值。Kind 字段为空或"code"都走门禁（向后兼容
// 老 task 无 Kind 字段）；只有显式"generic"才不走门禁。
const TaskKindGeneric = "generic"

// TaskKindTask 是「小修任务」的 kind：它不绑定 change、也不需要 goal 契约，
// 但仍走 implement/verify/complete 三道门禁——它是给人和审计看的标记，
// 不是绕过门禁的开关（任务本来就是一等入口，不带 --change 也能开工）。
const TaskKindTask = "task"

// IsGeneric reports whether the task is the non-gated type (Kind == generic).
//
// IsGeneric 报告 task 是否为非门禁类型（Kind=="generic"）。generic task 承载调研/设计/纯
// 接续工作，不走 implement→verify→complete 门禁，complete 只记事实。
func (s *TaskState) IsGeneric() bool { return s.Kind == TaskKindGeneric }

// HasContinuity reports whether the task carries any continuity content (any of
// goal/plan/decisions/next/blockers/ findings/artifacts is non-empty).
//
// HasContinuity 报告 task 是否携带任何接续内容（goal/plan/decisions/next/blockers/
// findings/artifacts 任一非空）。用于判断 resume 是否有结构化上下文可拉回。
func (s *TaskState) HasContinuity() bool {
	return s.Goal != "" || s.Plan != "" ||
		len(s.Decisions) > 0 || len(s.NextSteps) > 0 ||
		len(s.Blockers) > 0 || len(s.Findings) > 0 || len(s.Artifacts) > 0
}

// AddSession anchors (sid, tool) to the task (session-deduped).
//
// AddSession 把 (sid, tool) 锚定到 task（session 去重）。多向锚定：跨工具/跨会话接续时，接手方
// 把自己的 session+工具挂上，task 即记录所有参与方。同时回填单值 SessionID（创建方语义）
// 保持向后兼容——老代码读 SessionID 仍拿到首个 session。
//
// tool 为空时不回退 OriginTool：接手方（attach/resume）若 tool 探测失败却回退到创建方
// OriginTool，会把 claude-code 接手的 session 错误归属成 pi——attach 的整个存在意义就是跨工具
// 锚定，错误归属让它失效。创建方 task start 显式传 OriginTool；显示侧 SessionTools() 对空
// tool 做 OriginTool 兜底（存储存原值，显示做回退，分层正确）。
func (s *TaskState) AddSession(sid, tool string) {
	if sid == "" {
		return
	}
	// 只对本机链接去重：同 sid 的导入幽灵（跨机器碰撞）不能吞掉本次本机 attach——幽灵语义见
	// SessionLink.Imported。
	for _, l := range s.SessionLinks {
		if !l.Imported && l.SessionID == sid {
			return
		}
	}
	s.SessionLinks = append(s.SessionLinks, SessionLink{
		SessionID: sid,
		Tool:      tool,
		JoinedAt:  time.Now(),
	})
	if s.SessionID == "" {
		s.SessionID = sid
	}
}

// SessionTools returns the deduped list of tools that participated in this task
// (in first-appearance order).
//
// SessionTools 返回参与过本 task 的工具去重列表（按首次出现序）。供 resume/看板显示谁参与过。
// 空 Tool 的 SessionLink（创建方 task start 时 OriginTool 探测失败留下的空 tool）用 OriginTool
// 兜底显示——存储层 AddSession 不回退（避免接手方 session 错误归属到创建方工具），显示层
// per-link 兜底让看板不漏创建方。
func (s *TaskState) SessionTools() []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range s.SessionLinks {
		tool := l.Tool
		if tool == "" {
			tool = s.OriginTool
		}
		if tool != "" && !seen[tool] {
			seen[tool] = true
			out = append(out, tool)
		}
	}
	return out
}

// HasSession reports whether sid is already anchored to this task as a LOCAL
// session.
//
// HasSession 报告 sid 是否已作为本机 session 锚定到本 task。Imported（幽灵）链接被忽略：幽灵只记录
// 该 sid 在另一台机器上参与过，不代表本机 session 已锚定——故即便导入了同 id 的幽灵（跨机器碰撞），
// 本机 attach 仍照常进行。统计幽灵用 HasAnySession。
func (s *TaskState) HasSession(sid string) bool {
	for _, l := range s.SessionLinks {
		if l.Imported {
			continue
		}
		if l.SessionID == sid {
			return true
		}
	}
	return false
}

// HasAnySession reports whether any link (local OR imported ghost) carries sid.
//
// HasAnySession 报告是否有任意链接（本机或导入幽灵）携带 sid——用于关心完整溯源记录处（如重复 import
// 去重），区别于回答「本机是否已锚定」的 HasSession。分离二者使 attach 路径绝不会把幽灵当本机锚点。
func (s *TaskState) HasAnySession(sid string) bool {
	for _, l := range s.SessionLinks {
		if l.SessionID == sid {
			return true
		}
	}
	return false
}

// AddDecision appends a decision (auto-filling ID and time).
//
// AddDecision 追加一条决策（自动补 ID 和时间）。
func (s *TaskState) AddDecision(d Decision) {
	if d.ID == "" {
		d.ID = NewContinuityID("d")
	}
	if d.DecidedAt.IsZero() {
		d.DecidedAt = time.Now()
	}
	s.Decisions = append(s.Decisions, d)
}

// AddNext appends a next step.
//
// AddNext 追加一条下一步。
func (s *TaskState) AddNext(step string) {
	if step == "" {
		return
	}
	s.NextSteps = append(s.NextSteps, step)
}

// AddBlocker appends a blocker (defaulting to open).
//
// AddBlocker 追加一条阻塞（默认 open）。
func (s *TaskState) AddBlocker(b Blocker) {
	if b.ID == "" {
		b.ID = NewContinuityID("b")
	}
	if b.RaisedAt.IsZero() {
		b.RaisedAt = time.Now()
	}
	if b.Status == "" {
		b.Status = "open"
	}
	s.Blockers = append(s.Blockers, b)
}

// ResolveBlocker marks the blocker with the given ID as resolved (with a
// resolution note).
//
// ResolveBlocker 把指定 ID 的阻塞标为 resolved（附 resolution 说明）。未找到返 false。
func (s *TaskState) ResolveBlocker(id, resolution string) bool {
	for i := range s.Blockers {
		if s.Blockers[i].ID == id {
			s.Blockers[i].Status = "resolved"
			s.Blockers[i].Resolution = resolution
			return true
		}
	}
	return false
}

// OpenBlockers returns all unresolved (open) blockers.
//
// OpenBlockers 返回所有未解决（open）阻塞。
func (s *TaskState) OpenBlockers() []Blocker {
	var out []Blocker
	for _, b := range s.Blockers {
		if b.Status == "open" || b.Status == "" {
			out = append(out, b)
		}
	}
	return out
}

// AddFinding appends a cross-tool finding.
//
// AddFinding 追加一条跨工具发现。
func (s *TaskState) AddFinding(f Finding) {
	if f.ID == "" {
		f.ID = NewContinuityID("f")
	}
	if f.RaisedAt.IsZero() {
		f.RaisedAt = time.Now()
	}
	if f.Status == "" {
		f.Status = "open"
	}
	s.Findings = append(s.Findings, f)
}

// ResolveFinding marks the finding with the given ID as fixed.
//
// ResolveFinding 把指定 ID 的 finding 标为 fixed。未找到返 false。
func (s *TaskState) ResolveFinding(id string) bool {
	for i := range s.Findings {
		if s.Findings[i].ID == id {
			s.Findings[i].Status = "fixed"
			return true
		}
	}
	return false
}

// --- 分派方法（assignment）---

// HasAssignment reports whether the task is delegated to an agent (Assignment !=
// nil).
//
// HasAssignment 报告 task 是否已分派给某 agent（Assignment != nil）。
func (s *TaskState) HasAssignment() bool { return s.Assignment != nil }

// IsOfferedTo reports whether the task is offered (awaiting claim) to the given
// agent.
//
// 注意：mine 按 Assignment.Agent 匹配全状态（含 delivered/failed/canceled），不用此方法——
// IsOfferedTo 是状态机谓词，供未来 hook/TTL 判定 offered 待认领态用。agent 归一化是调用方职责，
// 使存储层保持 agent-neutral。
func (s *TaskState) IsOfferedTo(agent string) bool {
	return s.Assignment != nil && s.Assignment.Status == AssignOffered && s.Assignment.Agent == agent
}

// AssignTo creates an offered-status Assignment delegating the task to agent.
//
// AssignTo 创建一个 offered 状态的 Assignment，把 task 派给 agent。若已存在分派则拒绝（改派走专门
// 的 reassign 路径以记录原 owner），故 task 绝不静默易主。by 是发起派发的编排器 agent。
func (s *TaskState) AssignTo(agent, role, by string) error {
	if agent == `` {
		return ErrAssignmentEmptyAgent
	}
	if s.Assignment != nil {
		return ErrAssignmentExists
	}
	now := time.Now()
	s.Assignment = &Assignment{
		Agent:     agent,
		Role:      role,
		Status:    AssignOffered,
		OfferedBy: by,
		OfferedAt: &now,
	}
	return nil
}

// Claim transitions offered→claimed, anchoring owner work.
//
// Claim 把 offered→claimed，锚定 owner 工作。要求认领 agent 匹配派发的 Agent（派给 kimi 的任务
// reasonix 不能认领），且 status 非 offered（已认领/已交付/已取消）则拒绝。认领成功后由调用方
// （CLI 层）设 session 的 active-task-ref（认领 = 开始工作）——不放存储方法，使方法不耦合 session/root。
func (s *TaskState) Claim(agent string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Agent != agent {
		return ErrClaimWrongAgent
	}
	if s.Assignment.Status != AssignOffered {
		return ErrClaimNotOffered
	}
	now := time.Now()
	s.Assignment.Status = AssignClaimed
	s.Assignment.ClaimedAt = &now
	return nil
}

// Deliver transitions claimed→delivered — the signal that unblocks dependents.
//
// Deliver 把 claimed→delivered——这是放行依赖方的信号。要求 claimed（禁止 offered→delivered 跳跃）。设 DeliveredAt。
func (s *TaskState) Deliver() error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignClaimed {
		return ErrDeliverNotClaimed
	}
	now := time.Now()
	s.Assignment.Status = AssignDelivered
	s.Assignment.DeliveredAt = &now
	return nil
}

// Question transitions claimed→input-required, recording a回抛 (worker needs the orchestrator/human to
// clarify before proceeding). Requires claimed. The orchestrator's answer (task answer) appends this
// question into Decisions so the resolution is traceable.
//
// Question 把 claimed→input-required，记一条回抛（worker 需编排器/人澄清后才能继续）。要求 claimed。
// 编排器的答复（task answer）会把这个 question 追加进 Decisions，使决议可追溯。
func (s *TaskState) Question(content string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignClaimed {
		return ErrQuestionNotClaimed
	}
	now := time.Now()
	s.Assignment.Status = AssignInputRequired
	s.Assignment.LastQuestion = content
	s.Assignment.QuestionAt = &now
	return nil
}

// Answer transitions input-required→claimed, recording the orchestrator's resolution as a Decision so
// the回抛's outcome is durable (survives compaction, visible cross-tool). Requires input-required.
//
// Answer 把 input-required→claimed，把编排器的答复记成一条 Decision，使回抛的结局持久（抗压缩、跨工具可见）。要求 input-required。
func (s *TaskState) Answer(content string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignInputRequired {
		return ErrAnswerNotInputReq
	}
	s.Assignment.Status = AssignClaimed
	if content != `` {
		q := s.Assignment.LastQuestion
		s.AddDecision(Decision{Content: content, By: s.Assignment.OfferedBy, Rationale: q})
	}
	// The回抛 is now resolved — clear its text so a later deliver / re-open does not surface stale
	// "current question" content to a reader (mirrors Abandon clearing ClaimedAt on the reverse
	// transition). QuestionAt (the timestamp) is kept as history; only the pending text is ephemeral.
	//
	// 回抛已解决——清其文本，使后续 deliver/re-open 不向读者暴露陈旧的「当前问题」内容（镜像
	// Abandon 在反向转换时清 ClaimedAt）。QuestionAt（时间戳）作为历史保留；仅 pending 文本是短暂的。
	s.Assignment.LastQuestion = ``
	return nil
}

// Fail transitions claimed→failed, recording why the owner could not complete
// it.
//
// Fail 把 claimed→failed，记录 owner 为何无法完成。要求 claimed。
func (s *TaskState) Fail(reason string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignClaimed {
		return ErrFailNotClaimed
	}
	s.Assignment.Status = AssignFailed
	s.Assignment.FailReason = reason
	return nil
}

// Cancel transitions a non-terminal task
// (offered/claimed/input-required)→canceled, recording the orchestrator's reason
// for withdrawing the delegation.
//
// Cancel 把非终态 task（offered/claimed/input-required）→canceled，记录编排器撤回分派的原因。终态（delivered/failed/canceled）不能 cancel。
func (s *TaskState) Cancel(reason string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	switch s.Assignment.Status {
	case AssignOffered, AssignClaimed, AssignInputRequired:
		s.Assignment.Status = AssignCanceled
		s.Assignment.CancelReason = reason
		return nil
	default:
		return ErrCancelTerminal
	}
}

// Reopen transitions delivered→claimed when a delivered task is found to have a
// bug.
//
// Reopen 把 delivered→claimed，用于交付后发现 bug。原因记入 assignment 供追溯。
func (s *TaskState) Reopen(reason string) error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignDelivered {
		return ErrReopenNotDelivered
	}
	s.Assignment.Status = AssignClaimed
	s.Assignment.DeliveredAt = nil
	s.Assignment.AutoDelivered = false
	s.Assignment.FailReason = reason
	return nil
}

// IsReopened reports whether a delivered task was sent back for rework via Reopen.
//
// IsReopened 报告一个已交付任务是否被 Reopen 打回返工。Reopen 落在 claimed（或再经
// Question 到 input-required）且置 FailReason——而非 failed 状态上的 FailReason 没有其他
// 写入方（Fail() 只在进入 failed 终态时设置；import 会清空），故 (offered|claimed|
// input-required)+FailReason 唯一标识 reopen 形态。offered 纳入是因为 Abandon() 不清
// FailReason：reopen→claimed→（认领方失联）→reclaim→offered 会留下残留，少了这个分支，
// 被回收的返工会重新落入完成免疫而彻底隐形（review M1 复审）。区分的意义：IsComplete()
// 跨 reopen 刻意保持 true（gate 历史保留）——基于完成态的消费者（assignmentInFlight 的
// 僵尸免疫与 mine 的 complete 渲染）不得把 reopen 的任务当成已完成，否则卡住的返工会被
// 静默隐藏（2026-08-18 脱节修复的 review M1）。
func (s *TaskState) IsReopened() bool {
	if s == nil || s.Assignment == nil {
		return false
	}
	switch s.Assignment.Status {
	case AssignOffered, AssignClaimed, AssignInputRequired:
		return s.Assignment.FailReason != ``
	}
	return false
}

// Abandon transitions claimed→offered (TTL recovery for a claimed task whose
// owner went away).
//
// Abandon 把 claimed→offered（claimed 的 owner 失联时的 TTL 回收）。AbandonedCount++（在 mine/health
// 上浮的僵尸信号）并清 ClaimedAt 使其重新 offered。要求 claimed。TTL 触发是 forge task reclaim
// （cli/task_assignment.go runTaskReclaim），它扫描 IsClaimedStale 任务并调用本方法。
func (s *TaskState) Abandon() error {
	if s.Assignment == nil {
		return ErrNoAssignment
	}
	if s.Assignment.Status != AssignClaimed {
		return ErrAbandonNotClaimed
	}
	s.Assignment.Status = AssignOffered
	s.Assignment.ClaimedAt = nil
	s.Assignment.AbandonedCount++
	now := time.Now()
	s.Assignment.AbandonedAt = &now
	return nil
}

// continuityCounter 保证同一进程内同一纳秒生成的 continuity ID 也不碰撞（Windows 时钟低精度 /
// 测试连续调用会让 UnixNano 相同）。resolve/resolveFinding 按 ID 精确命中，碰撞会让「解决
// 第二条却命中首条」——对 resolve 准确性是真实 bug，故加原子递增 seq 后缀。
//
// 但 seq 是进程内变量，跨 forge 进程各自从 0 开始；UnixNano 在 Windows 约 15ms 分辨率。两个
// 并行 forge 进程在 15ms 窗口内同 prefix 调用会拿到相同 nano + 相同 seq → 碰撞。故再加 4 字节
// crypto/rand 后缀彻底去碰撞（跨进程碰撞概率从 15ms 并行窗口降到 2^-32）。
var continuityCounter uint64

// NewContinuityID generates a short unique ID for continuity entities
// (Decision/Blocker/Finding): prefix + UnixNano base36 (time-monotonic) +
// atomic seq (in-process same-nano dedup) + 4 random bytes (cross-process).
//
// NewContinuityID 生成 continuity 实体（Decision/Blocker/Finding）的短唯一 ID：前缀 +
// UnixNano base36（时间序单调）+ 原子 seq（进程内同纳秒去重）+ 4 字节随机（跨进程去碰撞）。
func NewContinuityID(prefix string) string {
	seq := atomic.AddUint64(&continuityCounter, 1)
	nano := strconv.FormatInt(time.Now().UnixNano(), 36)
	var b [4]byte
	if _, err := crand.Read(b[:]); err != nil {
		// crypto/rand rarely fails; on degradation, nano+seq still guarantees intra-process uniqueness (cross-process theoretical collision window 15ms).
		// crypto/rand 极少失败；退化时仍由 nano+seq 保证进程内唯一（跨进程理论碰撞窗口 15ms）。
		return prefix + nano + "-" + strconv.FormatUint(seq, 36)
	}
	return prefix + nano + "-" + strconv.FormatUint(seq, 36) + "-" + hex.EncodeToString(b[:])
}

// IntentEntry 是 intent 段的一条追加式注记（vNext P3）。只有追加入口
// （cli forge task intent），没有覆写/删除入口——意图的历史即决策史。
type IntentEntry struct {
	TS      time.Time `json:"ts"`
	Text    string    `json:"text"`
	Session string    `json:"session,omitempty"`
}

// ChecklistItem 是 checklist 段的一条勾选项。ID 从 1 顺序分配（drop 不复用），
// 勾选状态即进度——跨会话/断点存活，task-complete 硬门禁消费。
type ChecklistItem struct {
	ID     int        `json:"id"`
	Desc   string     `json:"desc"`
	Done   bool       `json:"done"`
	DoneAt *time.Time `json:"done_at,omitempty"`
}

// UntickedChecklist 返回尚未勾选的 checklist 项（task-complete 硬门禁与测试共用）。
func (s *TaskState) UntickedChecklist() []ChecklistItem {
	var out []ChecklistItem
	for _, c := range s.Checklist {
		if !c.Done {
			out = append(out, c)
		}
	}
	return out
}

// GoalContract 是任务启动时钉住的 goal 契约引用（task-goal-contract）。
//
// Path 为仓库相对路径（正斜杠），SHA256 是文件原始字节的哈希；Change 是来源
// change id（用 --goal-file 启动时为空）。门禁只认哈希：内容一致性由
// 重算哈希判定，State 里不重复存五段正文（避免双写漂移）。
type GoalContract struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Change string `json:"change,omitempty"`
}

// Checkpoint 是 forge task checkpoint 记下的工作树快照（git stash create 的不可达提交）。
type Checkpoint struct {
	ID    string `json:"id"`
	Ref   string `json:"ref"`
	Head  string `json:"head"`
	At    string `json:"at"`
	Label string `json:"label,omitempty"`
}
