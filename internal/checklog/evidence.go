package checklog

import (
	"strings"
	"time"
)

// EvidenceChain aggregates a task’s scattered checklog evidence entries into a structured view of claimed verifications and deterministic support.
//
// EvidenceChain 把一个任务散落在 checklog.jsonl（含归档历史）里的证据条目，
// 聚成"声称做了哪些验证、其中多少有 deterministic 证据"的结构化视图。
//
// 它是路线 1（证据链底座）的核心产出：review 子 agent 不再只能看 diff，
// 而是先看本任务是否有足够 deterministic 证据支撑"完成"声明——对冲 LLM-judge
// 看不出"agent 跳过前置就声明完成"的盲区。
type EvidenceChain struct {
	TaskRef string
	// Entries are time-ordered (from LoadForTask).
	//
	// Entries 按时间序（来自 LoadForTask）。Source 为空的旧条目按 SourceForCheck
	// 在分桶时兜底推断，但 Entries 内保留原值（不回填），调用方需显式推断时自理。
	Entries []Entry
	// Deterministic: count of entries with Source=deterministic (including empty-Source fallback).
	//
	Deterministic int // Source=deterministic（含空 Source 兜底）的条目数
	// AgentClaim: count of entries with Source=agent-claim.
	//
	AgentClaim int // Source=agent-claim 的条目数
	// UsedEscapeHatch reports whether the task used a verification-class escape hatch.
	//
	// UsedEscapeHatch 报告本任务是否用了验证类逃生舱
	// （FORGE_TEST_COVERAGE / FORGE_ACCEPTANCE_GATE / FORGE_SKILL_DECISIONS——跳过真验证的 gate-bypass）。
	// 逃生是合法工具，但"完成"声明若靠跳过验证 gate 撑住，可信度必须打折——Strength 据此 cap 到 Weak
	// （方案5：让逃生有代价，对冲"硬门禁 + 全局逃生舱 = 假硬门禁"的反噬）。
	//
	// work-activity 逃生（FORGE_WORK_ACTIVITY）不置本标志：它是节奏门禁（要求门禁间有工具调用——
	// 防 agent 不读代码直跳门禁），非验证门禁。用它不靠跳过验证撑住"完成"，cap 会惩罚合理的批量重构
	// 逃生（重构/迁移/拆除任务）并虚高盲区率。见 isRhythmEscapeHatch。
	UsedEscapeHatch bool
}

// Total returns the total number of evidence entries (deterministic + agent-claim).
//
// Total 返回证据条目总数（deterministic + agent-claim）。
func (ec EvidenceChain) Total() int {
	return ec.Deterministic + ec.AgentClaim
}

// Ratio returns the deterministic proportion of the evidence: Deterministic/Total. 1.0 = fully supported by deterministic; 0.0 = no deterministic evidence.
//
// Ratio 返回证据中 deterministic 占比：Deterministic/Total。
// 1.0 = 完全由 deterministic 支撑；0.0 = 无 deterministic 证据。Total==0 时返回 0——
// 调用方应先看 Strength()==NoData 来区分「无证据」与「全是 agent-claim」。
func (ec EvidenceChain) Ratio() float64 {
	if ec.Total() == 0 {
		return 0
	}
	return float64(ec.Deterministic) / float64(ec.Total())
}

// EvidenceStrength discretizes Ratio into review-actionable tiers.
//
// EvidenceStrength 把 Ratio 离散成 review 可据以行动的档位。重点不是数字本身，
// 而是它该"驱动"什么：一个"完成"声明主要靠 agent 自述撑着（Weak/Unverified），
// 正是 LLM-judge 盲区所在（agent 跳过真实验证就声明完成）——此时 reviewer 必须
// 核查声称的验证是否真发生过，而不只读 diff。Strong=deterministic 占多数，声明可信。
//
// 档位（阈值 0.5 = "deterministic 占多数"）：
//   - NoData:     无任何证据（total 0）——中性，无可校准。
//   - Unverified: 有 agent-claim 但零 deterministic——声明全无实跑支撑，最高信号盲区。
//   - Weak:       有 deterministic 但 agent-claim 占多数（ratio<0.5）。
//   - Strong:     deterministic 占多数（ratio>=0.5）。
type EvidenceStrength int

const (
	NoData EvidenceStrength = iota
	Unverified
	Weak
	Strong
)

// String returns the human-readable tier name, for trace/review-status output.
//
// String 返回人类可读的档位名，供 trace/review-status 输出。
func (s EvidenceStrength) String() string {
	switch s {
	case NoData:
		return "NoData"
	case Unverified:
		return "Unverified"
	case Weak:
		return "Weak"
	case Strong:
		return "Strong"
	}
	return "Unknown"
}

// Calibration basis (2026-08): 55/55 escape-capped conclusions across all projects had
// ratio>=0.5 — every single cap landed on a would-be-Strong task; none were true
// weak-evidence claims. A flat cap taxed every escape regardless of evidence weight,
// inflating NudgeCount/盲区率 with noise and burying real signals (56 dashboard nudges,
// 0 real blind spots). The double threshold keeps escape costly in the general case
// (either thin evidence ratio<0.85 or shallow evidence det<20 → still capped) while
// recognizing that a heavily-evidenced task's single hatch use is marginal.
//
// escapeCapRatioFloor 与 escapeCapEvidenceFloor 是证据缩放逃生舱 cap 的双阈值：当
// Deterministic >= 20 且 Ratio >= 0.85 时，一次绕过的 gate 只占证据的边际份额，
// 不再 cap Strength。
//
// 校准依据（2026-08）：全部项目 55/55 被 escape-cap 的结论 ratio>=0.5——每一次 cap
// 都落在本该 Strong 的任务上，没有一条是真弱证据声明。无差别 cap 对每次逃生平价收税、
// 不看证据份量，让 NudgeCount/盲区率虚高、淹没真信号（面板 56 条 nudge、0 条真盲区）。
// 双阈值让逃生在一般情形仍有代价（证据占比不高 ratio<0.85 或证据不深 det<20 → 仍 cap），
// 同时承认重证据任务的一次逃生是边际信号。
const (
	escapeCapRatioFloor    = 0.85
	escapeCapEvidenceFloor = 20
)

// EscapeDowngradedStrength reports whether a verification-class escape hatch downgraded this task’s Strength.
//
// EscapeDowngradedStrength 报告本任务的 Strength 是否被验证类逃生舱 cap 降档
// （本该 Strong → Weak）。cap 规则的单一真相源——review.go 的盲区 ADVISORY 从本谓词
// 派生，不重复编码（策略单一来源、各层派生）。
//
// 边际逃生豁免：deterministic 证据压倒性占优（Ratio >= escapeCapRatioFloor 且
// Deterministic >= escapeCapEvidenceFloor）时，逃生是边际信号、不降档——校准依据
// 见 escapeCapRatioFloor。
func (ec EvidenceChain) EscapeDowngradedStrength() bool {
	if !ec.UsedEscapeHatch {
		return false
	}
	if ec.Ratio() >= escapeCapRatioFloor && ec.Deterministic >= escapeCapEvidenceFloor {
		return false
	}
	return ec.Ratio() >= 0.5
}

// Strength buckets the evidence chain into review-actionable tiers.
//
// Strength 把证据链分到 review 可行动的档位。语义与阈值见 EvidenceStrength 文档。
func (ec EvidenceChain) Strength() EvidenceStrength {
	if ec.Total() == 0 {
		return NoData
	}
	if ec.Deterministic == 0 && ec.AgentClaim > 0 {
		return Unverified
	}
	s := Weak
	if ec.Ratio() >= 0.5 {
		s = Strong
	}
	// 方案5：用了验证类逃生舱 = "完成"声明靠跳过验证 gate 撑住，不可评 Strong。cap 到 Weak——
	// 让逃生有代价而非仅记 log，对冲"硬门禁 + 全局逃生舱 = 假硬门禁"的反噬。用降档
	// 而非阻断：既保逃生合法（doc-only/生成码等正当场景），又让它不再免费。work-activity
	// （节奏门禁）不置 UsedEscapeHatch，故永不触发本 cap——见 isRhythmEscapeHatch。
	//
	// 证据缩放（2026-08 校准，见 escapeCapRatioFloor）：仅当证据压倒性占优时暂停 cap——
	// 其余情形维持。逃生在一切证据薄/浅的情形仍有代价。
	if s == Strong && ec.EscapeDowngradedStrength() {
		s = Weak
	}
	return s
}

// verificationChecks 是允许喂给 evidence strength 的 check 名【白名单】
// （fix/cleanup-batch，2026-08-29）。它把原先 18 子句的 observation 析取反转：
// 未正向列名的 check 一律是观察、绝不分桶——无论其 Source 写什么——对旧黑名单
// 的「未知 check 名陷阱」fail-safe（新增观察 check 不更新清单就会静默落进
// deterministic 桶、虚高 Strength）。对既有 check 语义等价：所列名单正是旧黑名单
// 曾经放行的验证/门禁类 check。
//
// 三个定义在 taskpipeline 的名字（acceptance / test-run /
// skill-decisions-advisory）以字面量重复——checklog 是叶子包，import
// taskpipeline 会成环（taskpipeline import checklog），与 types.go 的 Detail
// 前缀字面量同纪律。刻意【不】列入白名单（此前会计入分桶、现为观察——
// fail-safe 方向）：assignment-unclaimed（cli/task_assignment.go，恒 advisory
// 的流程标记）与以 hook 名入日志的 advisory hook 名（resume-reinject、
// init-suggest、mcp-scan、read-before-edit、freeze-guard、skill-scan、
// task-resume、tool-track）——负向/advisory 信号不得读作正向验证证据。
var verificationChecks = map[CheckName]bool{
	// auto-compile / assertion-check：阶段 D 起没有内嵌编译/断言 hook 实跑，
	// taskpipeline 的 implement 检查只留 advisory 记录（Checked=false，
	// Source 显式写 agent-claim）。白名单保留是因为证据测试仍按 check 名
	// 读这两条记录；真正决定分桶的是 Entry.Source，不再默认 deterministic。
	CheckAutoCompile:                      true, // auto-compile：advisory 记录（未实跑）
	CheckAssertion:                        true, // assertion-check：advisory 记录（未实跑）
	CheckTaskVerify:                       true, // task-verify：门禁推进（SourceForCheck 默认 agent-claim）
	CheckTaskComplete:                     true, // task-complete：门禁推进（同上）
	CheckName("acceptance"):               true, // taskpipeline.CheckNameAcceptance：实跑验收标准（deterministic 不可伪造）
	CheckName("acceptance-assert"):        true, // taskpipeline.CheckNameAcceptanceAssert：验收 v2 逐断言判定行（deterministic；guard：evidence_guard_test.go 对照 taskpipeline 源声明）
	CheckName("test-run"):                 true, // taskpipeline.CheckNameTestRun：实跑测试套件（deterministic 不可伪造）
	CheckName("skill-decisions-advisory"): true, // taskpipeline.CheckNameSkillDecisions：task-verify guardrail 判定
	CheckName("mutation-sampling"):        true, // taskpipeline.CheckNameMutationSampling：变异体注入实跑（oracle-pipeline L2a——forge 亲自变异/跑测试/数杀灭）
	CheckName("fuzz-run"):                 true, // taskpipeline.CheckNameFuzzRun：fuzz 引擎预算实跑（oracle-pipeline L2b）
}

// BuildEvidenceChain is a pure function: buckets entries already belonging to a task by source.
//
// BuildEvidenceChain 是纯函数：对已属于某任务的 entries 按来源分桶。Source 为空
// 的条目（旧数据，或未改造的记录点写入）按 SourceForCheck 兜底，保证旧 checklog
// 也能正确分桶，底座上线无需回填历史。
func BuildEvidenceChain(entries []Entry, taskRef string) EvidenceChain {
	ec := EvidenceChain{TaskRef: taskRef, Entries: entries}
	for _, e := range entries {
		// 白名单闸门（由原先 18 子句的 observation 黑名单反转而来，
		// fix/cleanup-batch 2026-08-29）：只有正向列名的验证类 check 才可喂给
		// evidence strength。其余——observation 类（scope-drift、cheat-scan、
		// escape-hatch、skill-trigger、……）、advisory hook 名 check、以及任何
		// 新增/未知 check 名——保留在 Entries（forge trace 会展示）但分桶计数跳过，
		// 无论其 Source 写什么。fail-safe：未来的观察 check 不再默认虚高
		// Strength；新增验证证据必须显式加入白名单。成员依据与刻意排除名单
		// 见 verificationChecks。
		if !verificationChecks[e.Check] {
			// 仅验证类逃生舱（test-coverage/acceptance/skill-decisions）置 cap 标志。
			// work-activity 是节奏门禁（门禁间工具调用），非验证——用它不靠跳过验证撑住"完成"，
			// 故不得 cap Strength（否则重构密集周会让盲区率虚高、对证据充分任务误触 RetrospectiveNudge）。
			if e.Check == CheckEscapeHatch && !isRhythmEscapeHatch(e.Detail) {
				ec.UsedEscapeHatch = true
			}
			continue
		}
		src := e.Source
		if src == "" {
			src = SourceForCheck(e.Check)
		}
		// 未执行的检查不计入任何一桶。taskpipeline 的实现门禁不再运行内嵌的编译/断言
		// 检查，但如实写下这两条 Checked=false 的记录——它们说的是「这项检查没有跑」，
		// 与「agent 声称自己验证过」性质相反。计入声称会把一个验收实跑通过的任务判成
		// 证据弱，并提示「核查声称的验证是否真发生过」。
		// 只认这两个名字：Checked 是普通布尔值，磁盘上分不出「明确记为未执行」和
		// 「旧数据没有这个字段」，范围放宽会漏掉历史上真跑过的记录。
		if !e.Checked && (e.Check == CheckAutoCompile || e.Check == CheckAssertion) {
			continue
		}
		// 可信必须正向匹配：checklog.jsonl 是 agent 可写的，未知 Source 值（笔误、
		// 手改、注入）绝不能经兜底 else 落进 deterministic 桶——那是伪造后门。
		// 凡未正向命中 deterministic 的一律计为 agent-claim。
		switch src {
		case EvidenceDeterministic:
			ec.Deterministic++
		case EvidenceAgentClaim:
			ec.AgentClaim++
		default:
			// 空 Source 兜底后仍未知的值：计为 agent-claim。
			ec.AgentClaim++
		}
	}
	return ec
}

// rhythmEscapePrefixes 是节奏类逃生记录已知的固定开头。判定只看 Detail 的开头，不看整条文字。
//
// 节奏类记录都以固定形式写出，后面不拼人写的内容。写入方（taskpipeline/executor_check_activity.go）
// 与这份清单之间的漂移由 TestWorkActivityEscapeRowStaysRhythm 守住：跑真实写入方，再交给这里判定。
// 清单必须认得出每一代历史文案，否则旧数据的节奏类逃生会被当成验证类降档：
//   - work-activity：现行文案；8133c050（2026-07-22）之前的旧文案一并列出。写入方还在，
//     但现行流水线里没有门禁会调用它：task-verify 门禁于 7f70a161（2026-11-17）删除后，
//     门禁表只剩 task-implement（自动）和 task-complete（非自动，且是最后一道），而工作
//     节奏检查只对「非自动、且不是最后一道」的门禁运行。这两项目前只用于读旧数据。
//   - task-verify Stop 有界阻断：已经没有代码会产生（写入它的 embed_quality.go 已删除），
//     保留是为了读旧数据。
var rhythmEscapePrefixes = []string{
	"escape-hatch: work-activity gate bypassed",
	"escape-hatch: FORGE_WORK_ACTIVITY=disable (work-activity gate bypassed)",
	"escape-hatch: task-verify Stop bounded block bypassed",
}

// isRhythmEscapeHatch 报告一条 escape-hatch 条目是否描述节奏门禁的逃生
// （相对 test-coverage/acceptance/skill-decisions 等验证门禁）。work-activity 要求门禁之间有
// 工具调用——它是节奏/反抄近道门禁，非验证门禁：用它不代表"完成"靠跳过验证撑，故不得触发
// Strength cap。task-verify Stop 有界阻断（compat-commitments 第二节第 5 条 ④）同属流程节奏类，
// 同样不 cap Strength；逃生计入完成事实清单的逃生数（BuildTaskEvidence.Escapes）。
//
// 验证类的记录会带上人写的内容——豁免理由、finding 的 --none 申辩、变更记录的路径。过去在整条
// Detail 里找子串，其中只要出现 "work-activity"，验证类逃生就被当成节奏类、不再降档。
// 未知/空 detail 返回 false（→ cap）：未被显式识别的逃生舱保守按验证类对待。
func isRhythmEscapeHatch(detail string) bool {
	for _, prefix := range rhythmEscapePrefixes {
		if strings.HasPrefix(detail, prefix) {
			return true
		}
	}
	return false
}

// ForTask loads all evidence for a task from disk (including archived checklog-*.jsonl) and aggregates it.
//
// ForTask 从磁盘加载一个任务的全部证据（含归档 checklog-*.jsonl）并聚合，无时间上界
// （forge trace 语义）。Act 结论走 ForTaskUntil 以封印时刻截断。
func ForTask(root, taskRef string) (EvidenceChain, error) {
	return ForTaskUntil(root, taskRef, time.Time{})
}

// ForTaskUntil is ForTask bounded by until (zero = unbounded): the completion-claim evidence chain must stop at the seal instant.
//
// ForTaskUntil 是带上界的 ForTask（until 零值 = 无界）：完成声明的证据链必须止于封印
// 时刻（TaskState.SealedAt）。乙机实录：task-complete 门禁通过后 doc-gate 卡了两天，
// 期间 10 次重复 verify 自述 + 13 条异会话 hazard 拦截把 ratio 从 0.75 压到 0.22、
// 误判 Weak 并误触 RetrospectiveNudge（docs/design/harness-fixes-a-g-2026-09.md E.4）。
func ForTaskUntil(root, taskRef string, until time.Time) (EvidenceChain, error) {
	entries, err := LoadForTaskUntil(root, taskRef, until)
	if err != nil {
		return EvidenceChain{}, err
	}
	return BuildEvidenceChain(entries, taskRef), nil
}
