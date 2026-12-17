package tasktypes

import "time"

// model.go —— TaskState 内嵌的域结构体（自 taskpipeline 各文件拆出随模型下沉，
// 2026-09 代码普查 A3）。纯数据 + 纯方法；操作这些结构的执行层逻辑
// （ClaimLease/doc gate/规格校验/覆盖裁决）仍住 taskpipeline。

// Lease is one node's claim on a task (TaskState.lease).
//
// Lease 是一个节点对任务的认领（TaskState.lease）。
type Lease struct {
	HolderNode string `json:"holder_node"`       // fnode_<32hex>
	TsHLC      string `json:"ts_hlc"`            // 认领时刻 HLC
	TTLSec     int64  `json:"ttl_sec"`           // 租约时长（秒）
	Fencing    int64  `json:"fencing"`           // 单调任期号（合并决胜）
	ClaimedAt  int64  `json:"claimed_at_unixms"` // 认领时刻墙钟毫秒（TTL 判定用）
}

// ExpiresAt is the moment the lease lapses (claimed + TTL) — the single source of the expiry formula; ActiveAt / LeaseStatus / the dashboard projection all derive from it.
//
// ExpiresAt 是租约过期时刻（认领 + TTL）——过期公式的唯一出处；ActiveAt /
// LeaseStatus / 看板投影都从它派生。
func (l *Lease) ExpiresAt() time.Time {
	if l == nil {
		return time.Time{} // 与 ActiveAt 的 nil-safe 对称——导出方法不留给调用方裸调用陷阱
	}
	return time.UnixMilli(l.ClaimedAt).Add(time.Duration(l.TTLSec) * time.Second)
}

// ActiveAt reports whether the lease is unexpired at now (the single "expiry means free" rule — LeaseStatus and the dashboard feed both derive from it, no second copy).
//
// ActiveAt 报告租约在 now 时刻是否未过期（「过期即自由」规则的唯一出处——
// LeaseStatus 与 dashboard feed 都从它派生，不留第二份拷贝）。
func (l *Lease) ActiveAt(now time.Time) bool {
	if l == nil {
		return false
	}
	return now.Before(l.ExpiresAt())
}

// DocReview is the L2 evidence recorded by `forge task doc-review` after a rubric review (doc-review skill).
//
// DocReview 是 `forge task doc-review` 在 rubric 评审（doc-review skill）后记录的
// L2 证据。回检者不能是产出者（防作弊纪律 1）；HeadCommit 把评审绑定到代码
// 快照——评审后改文档则失效（freshness，与 acceptance 同构）。
type DocReview struct {
	Passed      bool      `json:"passed"`
	RubricScore int       `json:"rubric_score"`
	Round       int       `json:"round"`
	Reviewer    string    `json:"reviewer,omitempty"`
	ReviewedAt  time.Time `json:"reviewed_at,omitempty"`
	HeadCommit  string    `json:"head_commit,omitempty"`
	// DocsFingerprint pins the reviewed content (sha256 over changed-doc paths + contents, see DocContentFingerprint).
	//
	// DocsFingerprint 钉住被评审的内容（变更文档路径+内容的 sha256，见
	// DocContentFingerprint）。只绑 HEAD 会漏掉评审后 complete 前的未提交
	// 修改；指纹补上该盲区。v1.43.0 之前的评审为空 → 视为未设置（仅查 HEAD）。
	DocsFingerprint string `json:"docs_fingerprint,omitempty"`
	// SecondReviewer/SecondScore record the second judge for same-family borderline
	// reviews (rubric scoring discipline 6). The gate does NOT consume them.
	//
	// SecondReviewer/SecondScore 记录同家族 borderline（70-79）双评的第二评委
	// （rubric 评分纪律第 6 条：两家 id 与分数落档，不一致取低分——取低分在
	// skill 层执行，落档的 RubricScore 已是低分）。gate 不消费本字段——机器
	// 只负责让分歧率可统计（output-readability-gates-v2.md P1-A），分歧率高
	// 说明评委不稳，届时再决策升级 ensemble。零值 = 未双评（旧记录行为不变）。
	// SecondScore 不用 omitempty：0 是合法分，omitempty 会把它从 JSON 丢弃，
	// 留下 SecondReviewer 非空而分数消失的半份双评（恰是 CLI 成对校验要拦的形态）。
	SecondReviewer string `json:"second_reviewer,omitempty"`
	SecondScore    int    `json:"second_score"`
	// SelfReview marks a doc-review recorded by a session that ALSO authored the
	// task's changes (delivery-hardening 价-1b: producer sessions from toollog
	// Write/Edit attribution). The doc gate refuses to consume self-recorded
	// scores — the forensic case of "9 分被拦后自己录 92 分过关" closes here.
	// False = independent or attribution unknown (no producer telemetry →
	// fail-open).
	//
	// SelfReview 标记本条 doc-review 由同时是该任务改动生产者的会话记录
	//（delivery-hardening 价-1b：生产者集来自 toollog 的 Write/Edit 归因）。
	// doc gate 拒绝消费自录分数——「9 分被拦后自己录 92 分过关」的取证案例
	// 在此关闭。False = 独立，或归因未知（无生产者遥测 → fail-open）。
	SelfReview bool `json:"self_review,omitempty"`
}

// ArtifactRef is TaskState's verifiable pointer to a spec file (I5): Path is DataDir-relative (portable across machines), Hash is the content sha256 (first 16 hex).
//
// ArtifactRef 是 TaskState 指向 spec 文件的可验证指针（I5）：Path 相对 DataDir
// （跨机可移植——project key 在不同机器映射到不同绝对 DataDir），Hash 是内容 sha256
// 前 16 hex。失配 = 引用建立后文件被手改——按漂移上浮，绝不静默。
type ArtifactRef struct {
	Path      string    `json:"path"`
	Hash      string    `json:"hash"`
	UpdatedAt time.Time `json:"updated_at"`
	// Source is where the content was registered from: a repo-relative path when the file sits inside the repo, an absolute path otherwise, or "stdin". It does not take part in the hash; L1 lint uses its base name to pick the document type.
	//
	// Source 是登记时的内容来源：仓库内文件记仓库相对路径，仓库外记绝对路径，stdin 记
	// "stdin"。不参与哈希；L1 lint 用它选文档类型（落盘名统一是 <stage>.md，按落盘名永远
	// 匹配不到 survey 等类型）。旧状态无此字段时为空，行为不变。
	Source string `json:"source,omitempty"`
}

// ArtifactApproval is the human-approval record for a chain stage's artifact
// (artifact-chain-workflow.md §2 human tier): the approver signed the CONTENT
// (Hash = the ArtifactRef hash at approval time). Any later file change makes
// Hash mismatch → the approval is void (a hash that no longer matches the
// file is not an approval).
//
// ArtifactApproval 是产物链 stage 的人工审批记录（artifact-chain-workflow.md §2
// human 档）：审批签的是内容（Hash = 审批时刻的 ArtifactRef 哈希）。此后文件
// 一经改动哈希即失配 → 审批作废（与文件不再匹配的哈希不是审批）。
type ArtifactApproval struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Hash string    `json:"hash"`
	// Checked lists what the approver declared they reviewed (--checked, repeatable).
	// Empty on legacy approvals — a bare hash signature says the content was
	// signed, not what was looked at.
	//
	// Checked 记录审批人声明审过的内容（--checked，可重复）。存量审批为空——
	// 裸哈希签名只说明内容被签过，不说明看了什么。
	Checked []string `json:"checked,omitempty"`
	// ChainDigest pins the chain definition (schema.yaml) the approval was made under.
	// A later schema edit makes the approval stale — the approved graph is not the graph
	// that will run (docs/design/task-tree-guard.md §6). Empty on legacy approvals: they
	// predate the pin, and an empty digest must never read as drift.
	//
	// ChainDigest 钉住审批发生时的链定义（schema.yaml）。此后改 schema 即令审批 stale
	// ——批准的那张图已不是要跑的那张图（docs/design/task-tree-guard.md §6）。存量审批
	// 为空：它们早于该 pin，空 digest 绝不能被读成漂移。
	ChainDigest string `json:"chain_digest,omitempty"`
}

// Design tiers (docs/plans/design-stage-hardening-2026-10-proposal.md D4):
// how much design writing a change needs, named by the deliverable. Gate
// strength (artifact-chain advisory/rubric/human/hard) is a separate axis
// derived from the tier, never chosen by the user.
//
// 方案档位（docs/plans/design-stage-hardening-2026-10-proposal.md D4）：按"要写
// 多少"命名。门禁强度（artifact-chain 的 advisory/rubric/human/hard）是另一个
// 维度，由档位推导，不交给用户选。
const (
	DesignTierNone = "none" // 直接改：不写方案
	DesignTierMini = "mini" // 小方案：单文件
	DesignTierFull = "full" // 完整方案：需求/设计/任务三文件 + 人工批准
)

// DesignTierRank orders tiers (none < mini < full); unknown values rank -1.
//
// DesignTierRank 给档位排序（none < mini < full）；未知值返回 -1。
func DesignTierRank(tier string) int {
	switch tier {
	case DesignTierNone:
		return 0
	case DesignTierMini:
		return 1
	case DesignTierFull:
		return 2
	}
	return -1
}

// DesignTierDecision records how a task's design tier was decided: the tier the
// agent declared, the tier the deterministic hard triggers derived, the final
// tier (max of the two unless a reasoned downgrade), and the triggers that fired.
//
// DesignTierDecision 记录任务方案档位的判定过程：agent 声明档位、确定性硬触发器
// 推导档位、最终档位（取两者较高者，除非带理由下调）及命中的触发器。
type DesignTierDecision struct {
	Declared string   `json:"declared,omitempty"`
	Derived  string   `json:"derived,omitempty"`
	Final    string   `json:"final"`
	Reason   string   `json:"reason,omitempty"`   // 下调理由（Declared < Derived 时必填）
	Triggers []string `json:"triggers,omitempty"` // 命中的硬触发器（"规则名: 文件"）
}

// LoopExhaustion marks that the review→implement repair loop spent its budget
// or hit a recurrence, and machine-side iteration is over: the next complete
// attempt is blocked until a human resets the loop (终止权外置——循环的出口是
// 人，不是更多轮次；artifact-chain-workflow.md「回边语义」节机制一/二)。
//
// LoopExhaustion 标记审查回环耗尽：轮次预算用完或已解决 finding 复活——机器侧
// 迭代到此为止，下一次 complete 被拦，直到人工重置回环（终止权外置——循环的
// 出口是人，不是更多轮次；见「回边语义」节机制一/二）。
type LoopExhaustion struct {
	Reason string    `json:"reason"` // "rounds-exhausted" | "finding-recurrence"
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// Loop exhaustion reasons（机器可判定的两类耗尽：预算到顶 / 已解决 finding 复活）。
const (
	LoopReasonRounds     = "rounds-exhausted"
	LoopReasonRecurrence = "finding-recurrence"
)

// TaskOverrides holds the per-task escape-hatch settings.
//
// TaskOverrides 承载 per-task 逃生舱设置。优先于全局 env，是方案5 的「防泄漏」机制：
// 一个任务逃生（经 `forge task override`）不污染同 shell 的其他任务——全局 env 仍作
// CI/测试 fallback，但 per-task override 是推荐路径。值"disable"= 禁用对应门禁。
//
// 用了验证类逃生舱 → checklog CheckEscapeHatch → evidence Strength cap Weak（让逃生
// 有代价，对冲「硬门禁 + 全局逃生舱 = 假硬门禁」反噬；2026-08 起证据缩放——
// ratio>=0.85 且 det>=20 的重证据任务豁免，见 checklog.EscapeDowngradedStrength）。
// work-activity（节奏门禁）永不 cap Strength。
//
// 对应检查已删除的开关（skill-decisions、test-coverage、doc-gate、artifact-chain）不再
// 有命令行入口。它们的字段以「已废弃」的形式保留在下面，只为读旧的任务状态文件：
// 任务状态带有签名，签名是对这个结构体序列化后的字节计算的。删掉字段会让旧文件
// 解码后的字节与签名对不上，forge 会把一个没有被改过的文件报成「在 forge 之外被
// 修改」。所以字段留着，但没有任何代码读取或写入它们。
type TaskOverrides struct {
	// WorkActivity：现行流水线里没有门禁会调用工作节奏检查，这个开关不再有实际效果。
	// 字段保留的理由与下面四个已废弃字段相同——序列化键 overrides.work_activity 只增不删，
	// 旧的任务状态文件靠它通过签名校验。
	WorkActivity   string `json:"work_activity,omitempty"`
	AcceptanceGate string `json:"acceptance_gate,omitempty"` // "disable" 跳过 task-complete acceptance pre-flight 门禁
	// RedFirst 为 "disable" 时，task complete 不再因为「红记录没有跑到测试」而拒绝。
	// 只放行这一种拒绝：红记录没有转绿、红记录的提交不在当前历史里等仍然拒绝。
	// 设置时必须写理由（RedFirstReason），理由进审计记录和交付单。
	RedFirst       string `json:"red_first,omitempty"`
	RedFirstReason string `json:"red_first_reason,omitempty"`
	// GoalContract 为 "disable" 且 GoalContractReason 去掉首尾空白后非空时，task-implement 不再因为
	// goal 契约在任务启动后被改动或读不到而拒绝——只有标志、没有理由的豁免不生效
	// （taskpipeline.GoalContractOverridden）。理由进审计记录和交付单。
	// 与 RedFirst 一样只看 per-task Overrides，不支持环境变量。
	GoalContract       string `json:"goal_contract,omitempty"`
	GoalContractReason string `json:"goal_contract_reason,omitempty"`
	// Deprecated: 对应的检查已删除，命令行不再接受这些开关，也没有代码读写它们。
	// 字段只为让旧版本写出的任务状态文件能通过签名校验。
	SkillDecisions string `json:"skill_decisions,omitempty"`
	TestCoverage   string `json:"test_coverage,omitempty"`
	DocGate        string `json:"doc_gate,omitempty"`
	ArtifactChain  string `json:"artifact_chain,omitempty"`
}

// DesignPhase identifies a design phase involved in a task.
//
// DesignPhase 标识任务涉及的设计阶段。
type DesignPhase string

const (
	PhaseRequirement DesignPhase = "requirement" // 需求设计（PRD / 需求文档）
	PhaseAPI         DesignPhase = "api"         // API 设计（OpenAPI / proto / 接口定义）
	PhaseDatabase    DesignPhase = "database"    // 数据库设计（migrations / schema）
	PhaseFrontend    DesignPhase = "frontend"    // 前端设计（组件/页面/路由）
	PhaseBackend     DesignPhase = "backend"     // 后端设计（services / domain / 业务逻辑）
	PhaseTest        DesignPhase = "test-design" // 测试用例设计（test 文件）
)
