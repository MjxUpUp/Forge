package taskpipeline

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/criteria"
	"github.com/MjxUpUp/Forge/internal/tasktypes"
)

// CheckNameAcceptance 是 verify-acceptance 实跑验收标准后记的 checklog 条目
// （deterministic 源）。与 test-run 同理：forge 自己跑验收命令并看结果，不可伪造。
// 把 dev-workflow Plan 的 Run+Expected 验收标准从"plan 文本里飘着"变成"实跑留痕的
// deterministic 证据"——spec 即 gate，对冲 agent 自述"满足验收"的盲区。
const CheckNameAcceptance checklog.CheckName = "acceptance"

// MetaKeyAcceptancePassed / MetaKeyAcceptanceTotal are the Meta keys of the
// aggregate acceptance row (passed count / total count as decimal strings).
// The loop verdict's no-progress rule reads them instead of parsing Detail
// prose (loop-contract B1-2); rows written before this key exist are skipped.
//
// MetaKeyAcceptancePassed / MetaKeyAcceptanceTotal 是 acceptance 聚合行的 Meta 键
// （通过条数 / 总条数，十进制字符串）。循环判词的 no-progress 规则读它们而不是
// 解析 Detail 散文（loop 契约 B1-2）；此前没有该键的旧行跳过。
const (
	MetaKeyAcceptancePassed = "passed"
	MetaKeyAcceptanceTotal  = "total"
)

// parseOneAcceptance 解析单条 `run :: expected` 串为 AcceptanceCriterion。从
// ParseAcceptance 抽出，供 --accept 入口与 --plan-file 提取共用同一 :: 边界处理
// （尾部裸 :: / 两侧 trim / 空期望）。纯函数。
func parseOneAcceptance(s string) AcceptanceCriterion {
	// 行尾 `#REQ-n` 追溯标记先剥离（reqtrace.go，提案 D1）：再拆 ` :: `，Expected
	// 里不残留标记。
	s, traces := splitTrailingTraces(s)
	run, expected, found := strings.Cut(s, ` :: `)
	if !found {
		// 尾部裸 "::"/" ::"（无 expected）：剥掉，避免漏进 Run 命令误执行。
		// Cut 未命中时 expected 已是 ""，这里只校正 run。
		t := strings.TrimRight(s, ` `)
		if strings.HasSuffix(t, `::`) {
			run = t[:len(t)-len(`::`)]
		} else {
			run = s
		}
	}
	return AcceptanceCriterion{
		Run:      strings.TrimSpace(run),
		Expected: strings.TrimSpace(expected),
		Traces:   traces,
	}
}

// ParseAcceptance parses the raw string list from forge task start --accept into AcceptanceCriterion.
//
// ParseAcceptance 把 forge task start --accept 的原始串列表解析成 AcceptanceCriterion。
// 分隔符 ` :: `（空格-冒号-冒号-空格，命令里罕见）；无分隔符→整串作 Run、Expected 空
// （只看退出码 0）。尾部裸 ::（如 `go vet ::`，用户留空 expected）也视为无期望——否则
// :: 会漏进 Run 命令导致静默误执行。纯函数，便于单测。
func ParseAcceptance(raw []string) []AcceptanceCriterion {
	out := make([]AcceptanceCriterion, 0, len(raw))
	for _, s := range raw {
		out = append(out, parseOneAcceptance(s))
	}
	return out
}

// ParseAcceptanceFromPlan extracts acceptance criteria from the full Plan markdown text.
//
// ParseAcceptanceFromPlan 从 Plan markdown 全文提取验收标准，消除把 plan 里的
// Run/Expected 手抄到 --accept 的断口（dogfood 教训：靠自觉手抄必漏，且没抄时零信号——
// executor 的 acceptance advisory 只在 HasAcceptance() 时发，没登记即静默）。行扫描所有
// `Run: <cmd>` 行，配对紧随的 `Expected: <substr>` 行，合并成 `<cmd> :: <substr>` 串喂
// parseOneAcceptance（复用 --accept 全部 :: 边界处理）。
//
// 布局兼容：dev-workflow 阶段 2 的 Run/Expected 可集中写也可在每个 Task block 内联，全文
// 扫描一律捕获。边界：裸 `Run:`（无后续 Expected:）→ expected 空（只看退出码 0）；`Expected:`
// 前无 `Run:` → 孤立丢弃；前缀大小写敏感（Run:/Expected:）。配套：cli.task start 读取
// --plan-file 后调本函数，与显式 --accept 经 MergeAcceptance 去重。
// fenced 围栏识别：```/~~~ 之间的行视为代码示例（如 plan 贴的 shell 片段），其中的
// Run:/Expected: 不提取——原版无此识别会误提取代码示例里 Run: 开头的行。下方 for 循环
// 用 inFence 状态跳过围栏内容（isFenceMarker 判定围栏边界）。
func ParseAcceptanceFromPlan(plan string) []AcceptanceCriterion {
	var out []AcceptanceCriterion
	// pendingRun holds the previous Run: command not yet paired with Expected:; ""=none pending.
	var pendingRun string // 上一个 Run: 命令，尚未被 Expected: 配对；""=无待配对
	scanner := bufio.NewScanner(strings.NewReader(plan))
	// 对齐项目惯例（toolusage/skillseval/checklog/clone/hazard 等 6 处 scanner 全如此）：
	// 扩容单行上限到 1MB（默认 64KB——超 64KB 的内联 shell 会让 Scan 静默返回 false，
	// 后续 Run/Expected 块全丢，用户看到「0 条提取」实为「中途截断」）+ 循环后查 Err。
	// plan 的 Run 行不可能接近 1MB，Err 实际不触发；防御性返回已扫描部分而非吞错。
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	// inFence tracks being inside a fenced code block (between ```/~~~) → skip Run:/Expected: code examples.
	inFence := false // fenced code 围栏内（```/~~~ 之间）→ 跳过 Run:/Expected: 代码示例
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// fenced 围栏（```/~~~）切换 inFence：围栏内的 Run:/Expected: 是代码示例（如 plan
		// 贴的 shell 片段恰好含 Run: 开头行），不是验收标准，跳过。
		if isFenceMarker(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		switch {
		case strings.HasPrefix(line, `Run:`):
			// 上一个 Run 仍未配对 → 先落盘（裸 Run = 空期望，只看退出码 0）
			if pendingRun != "" {
				out = append(out, parseOneAcceptance(pendingRun))
			}
			pendingRun = strings.TrimSpace(strings.TrimPrefix(line, `Run:`))
		case strings.HasPrefix(line, `Expected:`):
			if pendingRun != "" {
				exp := strings.TrimSpace(strings.TrimPrefix(line, `Expected:`))
				out = append(out, parseOneAcceptance(joinRunExpected(pendingRun, exp)))
				pendingRun = ""
			}
			// Expected: 前无 Run: → 孤立，丢弃
		}
	}
	// 收尾：末尾裸 Run:（文件结束仍无 Expected: 配对，或 Err 中断前最后一条未配对 Run）。
	// 必须在 Err 检查之前——pendingRun 是已扫描的合法条目，Err 分支也该落盘它（与
	// 注释「已扫描的合法条目仍返回」一致），而非被提前 return 丢弃。
	if pendingRun != "" {
		out = append(out, parseOneAcceptance(pendingRun))
	}
	if err := scanner.Err(); err != nil {
		// 单行超 1MB 等极端情况：已扫描的合法条目（含上方落盘的末尾裸 Run）均返回，
		// 仅丢弃触发 Err 的超长行本身。plan 单行不可能接近 1MB，实际不触发。
		return out
	}
	return out
}

// MergeAcceptance merges two sets of acceptance criteria: base takes priority (explicit --accept), addition deduplicates by the (Run, Expected, Assertions) triple to fill in.
//
// MergeAcceptance 合并两组验收标准：base 优先（显式 --accept），addition 按
// (Run, Expected, Assertions) 三元组去重补充。
// 用于 --plan-file 提取与显式 --accept 共存：三元组与 MergeAcceptanceResults 的
// 结果匹配键同口径（spec 身份的单一键形）——同 Run 不同 Expected/断言集的两条是
// 两个不同检查，单 Run 键会把它们吞成一条（v2 断言集不同的补登被静默丢弃）。
// 完全相同的重复条目无论用哪个键结果都一样，三元组安全。
// 约束：返回值可能复用 base 底层数组（addition 非空且 base 有空余容量时 append 原地写），
// 调用后不应再使用 base slice（当前唯一调用方传入后即弃，安全）。
func MergeAcceptance(base, addition []AcceptanceCriterion) []AcceptanceCriterion {
	seen := make(map[string]struct{}, len(base))
	for _, c := range base {
		seen[acceptanceIdentity(c)] = struct{}{}
	}
	for _, c := range addition {
		key := acceptanceIdentity(c)
		if _, ok := seen[key]; ok {
			// 同一道题：追溯 ID 取并集（Traces 不进身份——两处声明同一命令追溯
			// 不同需求时不丢任何一边，提案 D1）。
			if len(c.Traces) > 0 {
				for i := range base {
					if acceptanceIdentity(base[i]) == key {
						base[i].Traces = mergeTraces(base[i].Traces, c.Traces)
						base[i].ExtractedTraces = mergeTraces(base[i].ExtractedTraces, c.ExtractedTraces)
						break
					}
				}
			}
			continue
		}
		base = append(base, c)
		seen[key] = struct{}{}
	}
	return base
}

// acceptanceIdentity renders the spec-identity key (Run, Expected, Assertions)
// shared by MergeAcceptance's dedup and MergeAcceptanceResults' result matching —
// one key shape for one spec identity, no drift between the two consumers.
//
// acceptanceIdentity 渲染 spec 身份键 (Run, Expected, Assertions)——MergeAcceptance
// 的去重与 MergeAcceptanceResults 的结果匹配共用：一个 spec 身份一种键形，
// 两个消费方之间无漂移。
func acceptanceIdentity(c AcceptanceCriterion) string {
	return c.Run + "\x1f" + c.Expected + "\x1f" + assertionsKey(c.Assertions)
}

// EnsureGoTestVerbose inserts -v into bare `go test ...` acceptance criteria in place.
//
// EnsureGoTestVerbose 原地改写 Run 为裸 `go test ...` 且缺 -v 的验收标准，在 test 后
// 插入 -v——没有它 go test 不输出 PASS 行，非空 Expected 子串（唯一关心输出的情形）
// 永不匹配（真实 usage 日志失败模式：agent 登记 `go test ./... :: PASS`，
// verify-acceptance 判负，只能 abort 重开任务）。v2 起输出消费型断言（contains /
// not-contains）与 Expected 同等对待：读输出的判定都需要 verbose，否则同一坑再现。
// Expected 空、断言集也无输出消费型（只看退出码 / 纯 file-*）与非字面 `go test`
// 的命令（gotestsum、shell 组合）不动。-v 输出保留 plain 输出的 ok/FAIL 行，
// 故原本匹配的子串仍匹配。返回被改写的原始 Run 串供调用方明示——登记的命令
// 绝不静默改写。
func EnsureGoTestVerbose(cs []AcceptanceCriterion) []string {
	var adjusted []string
	for i := range cs {
		if cs[i].Expected == "" && !hasOutputAssertion(cs[i].Assertions) {
			continue // 退出码/file-* 判定不需要 verbose 输出
		}
		if rewritten, ok := ensureGoTestVerboseRun(cs[i].Run); ok {
			adjusted = append(adjusted, cs[i].Run)
			cs[i].Run = rewritten
		}
	}
	return adjusted
}

// hasOutputAssertion reports whether the assertion set contains an output-consuming
// type (contains / not-contains) — those need `go test -v` output exactly like a
// non-empty Expected does.
//
// hasOutputAssertion 报告断言集是否含输出消费型（contains / not-contains）——
// 它们与非空 Expected 一样需要 `go test -v` 的输出。
func hasOutputAssertion(as []Assertion) bool {
	for _, a := range as {
		if a.Type == tasktypes.AssertionTypeContains || a.Type == tasktypes.AssertionTypeNotContains {
			return true
		}
	}
	return false
}

// hasFileAssertion reports whether any criterion carries a diff-judging
// (file-changed / file-untouched) assertion — the gate for lazily computing the
// task-changed file set (git cost only when actually consumed).
//
// hasFileAssertion 报告是否有条目挂着 diff 判定型（file-changed /
// file-untouched）断言——惰性实算任务变更文件集的闸（只在真被消费时付 git 成本）。
func hasFileAssertion(cs []AcceptanceCriterion) bool {
	for _, c := range cs {
		for _, a := range c.Assertions {
			if a.Type == tasktypes.AssertionTypeFileChanged || a.Type == tasktypes.AssertionTypeFileUntouched {
				return true
			}
		}
	}
	return false
}

// NormalizeGoTestRun 把一条判据命令归一化到「go test」的 verbose 形态：带 expected
// 的验收在 task start 会被改写成 `go test -v ...`，而 --accept-red 原样记录。红绿
// 比较若整串比较，合法流程会在 complete 处永久死锁——两侧都过这里。
func NormalizeGoTestRun(run string) string {
	if rewritten, ok := ensureGoTestVerboseRun(strings.TrimSpace(run)); ok {
		return rewritten
	}
	return strings.TrimSpace(run)
}

// ensureGoTestVerboseRun 是 EnsureGoTestVerbose 的单命令核心：run 是不带任何 -v 变体
// 的 `go test ...` 时返回 ok=true 与改写后命令；否则原样返回 (run, false)。
func ensureGoTestVerboseRun(run string) (string, bool) {
	fields := strings.Fields(run)
	if len(fields) < 2 || fields[0] != "go" || fields[1] != "test" {
		return run, false
	}
	for _, f := range fields[2:] {
		if f == "-v" || f == "--v" || strings.HasPrefix(f, "-v=") || strings.HasPrefix(f, "--v=") {
			return run, false
		}
	}
	// 插在 "test" 之后：`go test -v <rest>` 对任何后续 flag/包路径都合法（go test
	// 接受 flag 位于包参数之前）。
	fields = append(fields[:2:2], append([]string{"-v"}, fields[2:]...)...)
	return strings.Join(fields, " "), true
}

// judgeAcceptance 是 acceptance v1 三态判定的单一真相源：RunTestCommand 的 passed(exit 0)
// 与 Expected 子串比对。唯一消费方是 runAndJudgeCriterion（VerifyAcceptanceWithVerdicts 与
// VerifyHeldout 双套件经它共用）；v2 断言的判定在同文件的 assertion_judge.go 分派。
//
// 三态：passed=false → false；Expected 非空 → Contains(output, Expected)；否则 → true。
func judgeAcceptance(passed bool, output, expected string) bool {
	switch {
	case !passed:
		return false
	case expected != "":
		return strings.Contains(output, expected)
	default:
		// Exit code 0 and no expected substring.
		return true // 退出码 0 且无期望子串
	}
}

// RunSelectorMatchedNothing reports whether a `go test` invocation carried a -run
// selector that matched no test at all. go test exits 0 and prints
// "[no tests to run]" in that case, so a judge that only reads the exit code
// would seal a criterion whose test was renamed, deleted or moved to another
// package — the criterion still "passes" while checking nothing.
//
// RunSelectorMatchedNothing 报告 `go test` 带了 -run 选择器却一条测试都没匹配上。
// 这种情况 go 退出 0 并打印 "[no tests to run]"——只看退出码的判据会把
// 「测试被改名/删除/换了包」封印成通过（B1）。
func RunSelectorMatchedNothing(run, output string) bool {
	// 判定本体在 internal/criteria：change verify 也用同一份，避免两侧各写一套
	// 后一边修好、另一边继续把空跑当通过。
	return criteria.SelectorMatchedNothing(run, output)
}

// VerifyAcceptanceWithVerdicts actually runs each Run command of state's
// acceptance criteria, matches the Expected substring, fills back
// Passed/Output, and returns the per-assertion verdicts — the evidence-row
// payload for CLI (checklog:acceptance-assert rows). The task-changed file set
// is computed once per call (git cost amortized over all criteria); Run-less
// criteria with only file-* assertions skip command execution entirely.
//
// VerifyAcceptanceWithVerdicts 实跑 state 里每条验收标准的 Run 命令，比对 Expected
// 子串，回填 Passed/Output，并返回逐断言判定结果——CLI 记
// checklog:acceptance-assert 证据行的载荷。复用 RunTestCommand（与 forge verify
// --run-tests 同一执行路径）。Expected 非空→Passed = 输出含该子串；Expected 空→
// Passed = 退出码 0。不写 checklog——调用方（CLI）决定记录时机，本函数保持纯逻辑
// 可单测。v2 断言经 runAndJudgeCriterion 逐条判定（与 VerifyHeldout 同一分派）。
// 任务变更文件集每次调用只算一次（git 成本由全部条目摊销，且惰性——仅存在 file-*
// 断言时实算，纯 v1 任务零 git 开销）；无 Run 且断言全为 file-* 的条目完全跳过命令
// 执行。
//
// freshness 快照：除 AcceptedHeadCommit（实跑时 HEAD，保留作溯源）外，每条还记内容快照
// （AcceptedBaseCommit = 任务的 HeadCommit，AcceptedChangeHash =
// review.SourceChangesSince(base)）。CheckAcceptanceFresh 比对重算的内容指纹，故
// verify-acceptance 与 task-complete 之间的一次 commit（协议规定顺序）不再使快照过期
// ——只有验收后的真实源码改动才会。任务无可用 HeadCommit 时（老 state，或记录的 commit
// 被改写掉）内容字段留空，消费方回落旧的 HEAD 相等检查。
func VerifyAcceptanceWithVerdicts(root string, state *TaskState) []AssertionVerdict {
	var changed []string
	if hasFileAssertion(state.Acceptance) {
		changed = taskChangedFiles(root, state)
	}
	// 同因复发（loop 契约 B1-1）的"跑前"快照：ChangeHash 与改动文件内容指纹在执行
	// 任何验收命令【之前】算一次，整次验收共用。跑前算的意义：会改源码的验收命令
	// （go generate / jest -u / golden -update）不把自己的改动算成 agent 的一次尝试。
	// 与 AcceptedChangeHash（跑后算、供新鲜度比对）是两个字段，互不替代。
	preHash := ""
	if state.HeadCommit != "" {
		if h, _, err := TaskFingerprint(root, state, state.HeadCommit); err == nil {
			preHash = h
		}
	}
	preChanged := changedFileDigests(root, TaskChangedFiles(root, state))
	var verdicts []AssertionVerdict
	for i := range state.Acceptance {
		c := &state.Acceptance[i]
		for _, v := range runAndJudgeCriterion(root, c, changed) {
			v.CriterionIdx = i
			verdicts = append(verdicts, v)
		}
		if c.LastFailure != nil {
			c.LastFailure.ChangeHash = preHash
			c.LastFailure.Changed = preChanged
		}
		// 记实跑时的 HEAD 快照：forge_task_proof 据此判定 Passed 是否 fresh（== 当前 HEAD）。
		// 老无快照（空）→ proof v1 重跑兜底；有快照但 != HEAD → acceptance 基于旧代码，须重跑。
		c.AcceptedHeadCommit = GetHeadCommit(root)
		// 基于内容的 freshness 快照（见上方文档注释）。fail-safe 方向：任何错误（非 git
		// 目录、base 不可达）都让内容字段留空 → 消费方走 HEAD 相等兜底，绝不伪造指纹。
		c.AcceptedBaseCommit = ""
		c.AcceptedChangeHash = ""
		if state.HeadCommit != "" {
			if hash, _, err := TaskFingerprint(root, state, state.HeadCommit); err == nil {
				c.AcceptedBaseCommit = state.HeadCommit
				c.AcceptedChangeHash = hash
			}
		}
	}
	return verdicts
}

// MergeAcceptanceResults merges freshly-run acceptance results (the run-side copy carrying Passed/Output/AcceptedHeadCommit) into the AUTHORITATIVE on-disk state, matching by the (Run, Expected) pair.
//
// MergeAcceptanceResults 把实跑出的验收结果（携带 Passed/Output/AcceptedHeadCommit 的跑侧副本）
// 按 (Run, Expected) 二元组匹配合并进「权威」盘上状态。为 §13 丢更新修复而生：verify-acceptance 加载
// TaskState、（可能长时间）执行命令后，绝不能裸回写实跑前快照——期间并发 resume/decide 的写入
// 会被覆盖，丢的恰是 import 要保的接续数据。调用方在 per-task 锁内重载后经本函数合并：只有
// 验收「结果」字段（及可选的外来标记）落到最新状态上，spec/交接字段以最新状态为准；并发改过
// Run 的条目原样保留，不会被盖上另一条命令的结果。
func MergeAcceptanceResults(s *TaskState, results []AcceptanceCriterion, clearForeign bool) {
	for i := range s.Acceptance {
		for j := range results {
			// 匹配键是 (Run, Expected, Assertions) 三元组，不是单 Run（2026-08-16 二轮复审 +
			// spec-as-gate v2，leverage-points-landing.md L2）：同 Run 不同 Expected 的两条
			// criterion（如 `go version :: go version` 与 `go version :: NONEXISTENT`）是两个
			// 不同检查——单 Run 键会把第一条的结果盖到第二条上，实际失败的第二条被持久化成
			// Passed=true。v2 起 Assertions 同理是 spec 身份的一部分：同 Run 同 Expected 但
			// 断言集不同的两条是两个不同检查（assertionsKey 区分）。完全相同的重复条目无论用
			// 哪个键结果都一样，三元组安全。
			if results[j].Run != s.Acceptance[i].Run || results[j].Expected != s.Acceptance[i].Expected ||
				assertionsKey(results[j].Assertions) != assertionsKey(s.Acceptance[i].Assertions) {
				continue
			}
			s.Acceptance[i].Passed = results[j].Passed
			s.Acceptance[i].Output = results[j].Output
			s.Acceptance[i].AcceptedHeadCommit = results[j].AcceptedHeadCommit
			s.Acceptance[i].AcceptedBaseCommit = results[j].AcceptedBaseCommit
			s.Acceptance[i].AcceptedChangeHash = results[j].AcceptedChangeHash
			// FailHistory（loop 契约 B1-1）在权威盘上状态上维护：通过即清空；失败追加
			// 本次的跑前快照记录，只留最近 MaxAcceptanceFailHistory 条。没改代码的重跑
			//（ChangeHash 与上一条相同）不追加、只覆盖上一条——重跑不计数，也不能把
			// 已检出的同因复发顶出窗口（否则 agent 空跑一次就能清掉 escalate）。
			switch {
			case results[j].Passed:
				s.Acceptance[i].FailHistory = nil
			case results[j].LastFailure != nil:
				h := s.Acceptance[i].FailHistory
				if n := len(h); n > 0 && h[n-1].ChangeHash == results[j].LastFailure.ChangeHash {
					h[n-1] = *results[j].LastFailure
				} else {
					h = append(h, *results[j].LastFailure)
				}
				if n := len(h); n > tasktypes.MaxAcceptanceFailHistory {
					h = h[n-tasktypes.MaxAcceptanceFailHistory:]
				}
				s.Acceptance[i].FailHistory = h
			}
			break
		}
	}
	if clearForeign {
		s.AcceptanceForeign = false
	}
}

// changedFileDigests maps each changed repo-relative path to the first 12 hex
// of its content sha256 ("" for a deleted/unreadable file), capped at
// maxChangedDigests entries (sorted, so the cap is deterministic). Feeds
// AcceptanceFailure.Changed so a dead-end record can name the files that were
// touched between two failures.
//
// changedFileDigests 把每个改动的 repo 相对路径映射到内容 sha256 前 12 位（删除/
// 不可读为 ""），最多 maxChangedDigests 条（先排序，上限才确定）。供
// AcceptanceFailure.Changed 消费，让死路记录能点名两次失败之间动过的文件。
func changedFileDigests(root string, paths []string) map[string]string {
	if len(paths) == 0 {
		return nil
	}
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	if len(sorted) > maxChangedDigests {
		sorted = sorted[:maxChangedDigests]
	}
	out := make(map[string]string, len(sorted))
	for _, p := range sorted {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			out[p] = ""
			continue
		}
		sum := sha256.Sum256(data)
		out[p] = hex.EncodeToString(sum[:])[:12]
	}
	return out
}

// maxChangedDigests caps AcceptanceFailure.Changed.
//
// maxChangedDigests 是 AcceptanceFailure.Changed 的条数上限。
const maxChangedDigests = 50

// assertionsKey renders an assertion set as a canonical string key for result
// matching in MergeAcceptanceResults. Order-sensitive: the persisted slice is
// the spec identity — the same assertions in a different order is a different
// spec edit (and re-running verify-acceptance must not silently reuse a result
// merged under the old order). nil (v1 criteria) shares the empty key with
// other v1 criteria, so the v1 (Run, Expected) semantics are unchanged.
//
// assertionsKey 把断言集渲染成规范字符串键，供 MergeAcceptanceResults 的结果匹配。
// 顺序敏感：持久化的 slice 即 spec 身份——相同断言不同顺序视为一次 spec 编辑
// （重跑 verify-acceptance 不得静默复用按旧顺序合并的结果）。nil（v1 条目）与其他
// v1 条目共享空键——v1 的 (Run, Expected) 语义不变。
func assertionsKey(as []Assertion) string {
	var b strings.Builder
	for _, a := range as {
		fmt.Fprintf(&b, "%s\x1f%s\x1f%s\x1f%t\x1e", a.Type, a.Arg, a.Expected, a.Negate)
	}
	return b.String()
}

// truncateAcceptanceOutput 截断实跑输出到末尾 ~500 字节：失败信息在输出尾部，
// 保留尾部即可排查；同时避免大输出撑爆 TaskState JSON。关键：切点必须回退到 rune
// 边界——字节切点会落在多字节 UTF-8 字符中间（中文编译错误/异常栈常见），产出无效
// UTF-8，json.Marshal 落盘成 � 乱码，丢掉排查价值（本特性要的就是可追溯证据）。
func truncateAcceptanceOutput(s string) string {
	const maxBytes = 500
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		// Skip continuation bytes (10xxxxxx), retreat to the next rune's start byte.
		start++ // 跳过续字节（10xxxxxx），退到下一个 rune 起始字节
	}
	return `...(省略前部)...` + s[start:]
}

// isFenceMarker 判定一行是否 markdown fenced code 围栏边界（行首 >=3 个反引号或波浪号，
// 后可跟语言标注如 bash）。ParseAcceptanceFromPlan 据此跳过代码示例块内的 Run:/Expected:
// 误提取。反引号用字节码 96 比较，规避源码里写裸反引号串在 Windows Edit 的引号腐蚀坑。
func isFenceMarker(line string) bool {
	if len(line) < 3 {
		return false
	}
	first := line[0]
	if first != 96 && first != '~' { // 96 = '`'（反引号）；'~' 波浪号
		return false
	}
	return line[1] == first && line[2] == first
}

// acceptanceGateDisableEnv 让 task 可在 task-complete 处退出 acceptance pre-flight
// task-complete（symmetric to FORGE_TEST_COVERAGE）. 合法场景：验收标准不可机器执行、或
// 纯人工验收。CLI 在 BLOCKED 文案里明示此逃生舱（不静默绕过）；逃生 → checklog
// CheckEscapeHatch → evidence Strength cap Weak（有代价）。
const acceptanceGateDisableEnv = "FORGE_ACCEPTANCE_GATE"

// CheckAcceptanceFresh is task-complete's acceptance pre-flight — gives AcceptedHeadCommit a deterministic consumer (after MCP teardown this field is written by VerifyAcceptanceWithVerdicts but has no consumer, orphaned).
//
// CheckAcceptanceFresh 是 task-complete 的 acceptance pre-flight——给 AcceptedHeadCommit 补
// deterministic consumer（MCP 拆除后该字段在 VerifyAcceptanceWithVerdicts 写入但无消费方，成孤儿）。
// task 声明了 acceptance 时，每条必须同时满足：
//   - AcceptedHeadCommit 非空（跑过 forge task verify-acceptance，有实跑快照）
//   - 快照 FRESH：有内容快照（AcceptedBaseCommit 非空，2026-08-25 起由 VerifyAcceptanceWithVerdicts
//     写入）时 freshness = 重算的源码内容指纹
//     （review.SourceChangesSince(AcceptedBaseCommit)）等于 AcceptedChangeHash——verify 与
//     complete 之间的 commit（协议规定顺序）不再使快照过期，只有验收后的真实源码改动
//     才会。老 state（AcceptedBaseCommit 空）保持旧的 AcceptedHeadCommit==HEAD 相等检查。
//   - Passed == true（验收实跑通过）
//
// 任一不满足 → ok=false + reasons（给 BLOCKED 文案）。无 acceptance → 放行。非 git 目录：
// GetHeadCommit 返 ""，fresh 检查短路放行（与 VerifyAcceptanceWithVerdicts 的 NonGit 退化一致）。
// escape（per-task override / FORGE_ACCEPTANCE_GATE=disable）落 checklog 审计后放行。
//
// 设计对应 Emergence World affordance gate + Proof of Work：声称「验收过」须有 deterministic
// consumer 校验，否则就是孤儿字段的 sounds-like-verification（proof v2 快路径消费者随 MCP 拆除）。
func CheckAcceptanceFresh(root string, state *TaskState) (ok bool, reasons []string) {
	if len(state.Acceptance) == 0 {
		return true, nil
	}
	if escapeDisabled(state, escapeAcceptanceGate, acceptanceGateDisableEnv) {
		reason, owner := acceptanceGateOrigin(state)
		row := checklog.EscapeHatchEntry("acceptance-gate", reason, owner,
			`escape-hatch: acceptance gate bypassed (per-task override or FORGE_ACCEPTANCE_GATE=disable)`)
		row.TaskRef = state.TaskRef
		recordAudit(root, row)
		return true, nil
	}
	return acceptanceFreshCore(root, state)
}

// acceptanceFreshCore is the judging half of CheckAcceptanceFresh with no
// escape handling and no audit row: reads git (HEAD, TaskFingerprint) but never
// writes. Shared by the complete pre-flight and the loop verdict
// (loop-contract B1-2), which must stay side-effect free.
//
// acceptanceFreshCore 是 CheckAcceptanceFresh 的判定半边——不处理逃生舱、不落
// 审计行：会读 git（HEAD、TaskFingerprint），绝不写入。complete 预检与循环判词
// （loop 契约 B1-2）共用；判词必须无副作用。
func acceptanceFreshCore(root string, state *TaskState) (ok bool, reasons []string) {
	if len(state.Acceptance) == 0 {
		return true, nil
	}
	head := GetHeadCommit(root)
	// 非 git 目录短路放行：GetHeadCommit 返 "" 时 AcceptedHeadCommit 永远空（VerifyAcceptanceWithVerdicts
	// 非 git 退化也写空），下方 case 1「未实跑」会误命中致永远 BLOCKED。与文档契约（NonGit 短路）
	// 和 VerifyAcceptanceWithVerdicts 退化一致。Forge 显式支持非 git（IsGitRepo "degrades gracefully without git"）。
	if head == "" {
		return true, nil
	}
	for i := range state.Acceptance {
		c := &state.Acceptance[i]
		switch {
		case c.AcceptedHeadCommit == "":
			reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）未实跑（AcceptedHeadCommit 空）——先 forge task verify-acceptance`, i+1, c.Run))
		case c.AcceptedBaseCommit != "":
			// 内容快照 freshness（commit 不变式）：按同一 base 重算源码指纹比对。
			// base 不可达（历史被改写）时阻断并指引重锚——重跑 verify-acceptance
			// 会重写快照字段（base 仍死则内容字段回落为空，经新的
			// AcceptedHeadCommit 走 legacy HEAD 检查恢复），故不会像裸 HEAD 比较
			// 那样把任务永久卡死。
			cur, _, err := TaskFingerprint(root, state, c.AcceptedBaseCommit)
			switch {
			case err != nil:
				reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）基线 %s 不可达（历史改写）——重跑 forge task verify-acceptance 重锚快照`, i+1, c.Run, c.AcceptedBaseCommit))
			case cur != c.AcceptedChangeHash:
				reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）基于旧代码（验收后源码已变更）——重跑 forge task verify-acceptance`, i+1, c.Run))
			case !c.Passed:
				reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）未通过——修码使验收通过或调整验收标准`, i+1, c.Run))
			}
		// 此处 head 恒非空（空 HEAD 已在上方非 git 短路提前 return）。
		case c.AcceptedHeadCommit != head:
			reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）基于旧代码（快照 %s ≠ HEAD %s）——验收后改了码，重跑 forge task verify-acceptance`, i+1, c.Run, c.AcceptedHeadCommit, head))
		case !c.Passed:
			reasons = append(reasons, fmt.Sprintf(`验收 #%d（%s）未通过——修码使验收通过或调整验收标准`, i+1, c.Run))
		}
	}
	return len(reasons) == 0, reasons
}
