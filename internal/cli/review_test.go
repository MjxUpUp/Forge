package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/checklog"
	"github.com/MjxUpUp/Forge/internal/review"
	"github.com/MjxUpUp/Forge/internal/taskpipeline"
	"github.com/spf13/cobra"
)

// TestRenderReviewPassBlindSpot（方案3 blind_spot 触发）：forge review pass 是 stamp 决定性
// 动作，证据弱时（Weak/Unverified）须发 ADVISORY 提醒本次 review 盖在盲区证据上、reviewer 须已
// critic 级核验；证据可信（Strong）或无可校准（NoData）时静默不噪声。
func TestRenderReviewPassBlindSpot(t *testing.T) {
	// Unverified（零 deterministic）→ rubber-stamp 高风险 ADVISORY
	adv := renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 0, AgentClaim: 3})
	if !strings.HasPrefix(adv, "ADVISORY:") || !strings.Contains(adv, "零 deterministic") {
		t.Errorf("Unverified 应发 rubber-stamp ADVISORY，得 %q", adv)
	}

	// Weak（deterministic 占少数）→ 加核 ADVISORY
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 1, AgentClaim: 4})
	if !strings.HasPrefix(adv, "ADVISORY:") || !strings.Contains(adv, "占比低") {
		t.Errorf("Weak 应发加核 ADVISORY，得 %q", adv)
	}

	// Strong（deterministic 占多数）→ 静默（证据可信，不噪声）
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 4, AgentClaim: 1})
	if adv != "" {
		t.Errorf("Strong 应静默，得 %q", adv)
	}

	// NoData（无任何证据）→ 静默（无可校准）
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{})
	if adv != "" {
		t.Errorf("NoData 应静默，得 %q", adv)
	}

	// 方案5↔方案3 联动：Strong 但用了逃生舱 → Strength cap 到 Weak → 触发 ADVISORY（逃生有代价）。
	// 注意：ratio 实际不低（0.8），故措辞不报「占比低」而报「逃生舱」——点出真正原因是跳过 gate。
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 4, AgentClaim: 1, UsedEscapeHatch: true})
	if !strings.HasPrefix(adv, "ADVISORY:") || !strings.Contains(adv, "逃生舱") || strings.Contains(adv, "占比低") {
		t.Errorf("UsedEscapeHatch 致 Strong→Weak 应触发逃生舱 ADVISORY（非占比低），得 %q", adv)
	}

	// 2026-08 证据缩放 cap：重证据（ratio>=0.85 且 det>=20）+逃生 → 边际逃生不降档 →
	// Strength 保持 Strong → 静默。ADVISORY 从 checklog.EscapeDowngradedStrength 派生
	//（单一真相源），此处钉住派生在 ADVISORY 面的行为——逃生 ADVISORY 不得在证据充分
	// 的任务上触发（那正是平价税噪声）。
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 100, AgentClaim: 2, UsedEscapeHatch: true})
	if adv != "" {
		t.Errorf("重证据边际逃生应 Strong 静默（无 ADVISORY），得 %q", adv)
	}

	// 防假声明回归：ratio 本就低（0.25）且用了逃生舱 → Weak。此时「本不弱」是假声明
	//（0.25 确实低），必须回落「占比低」措辞——不能因 UsedEscapeHatch=true 就一刀切报逃生舱。
	// 失败场景：1 det + 3 agent-claim + escape，ratio=0.25；旧实现会输出「ratio=0.25 本不弱」误导。
	adv = renderReviewPassBlindSpot(checklog.EvidenceChain{Deterministic: 1, AgentClaim: 3, UsedEscapeHatch: true})
	if !strings.HasPrefix(adv, "ADVISORY:") || !strings.Contains(adv, "占比低") || strings.Contains(adv, "本不弱") {
		t.Errorf("ratio<0.5+escape 应回落占比低措辞（本不弱是假声明），得 %q", adv)
	}
}

// TestReviewContinuity_ReworkRoundRequiresSameReviewer 钉住自助刷新守卫
// （2026-08-25 gate-loopholes，取代 2026-08 的盖章后 advisory）：当
// `forge review pass` 重盖的基线自上次盖章以来【源码内容】已变——修复再提交的
// 循环形状——不带 `--reviewer` 的裸 pass 一律【拒绝】；复审由【同一个】已绑定的
// reviewer 承接（`--reviewer <同一 id>`，记 WARN re-review 审计）。换一个不同的
// id 被拒，除非显式 `--rotate-reviewer --reason` 留痕；--note 不能刷新基线。非源码
// 增量（amend commit message、内容不变）无需确认；同状态重复盖章（瞬态重试）
// 保持静默。动机：快照闭环（task-complete 硬阻断）只强制循环的「形状」；旧
// advisory 让修复者零复审零审计地自助刷新基线（真实 usage 日志案例：agent 被
// HARD 拦后直接自己重跑 `forge review pass` 放行）。
func TestReviewContinuity_ReworkRoundRequiresSameReviewer(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)

	const ref = `feat/recheck-req`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{TaskRef: ref, Branch: ref}); err != nil {
		t.Fatal(err)
	}

	first := captureStdout(t, func() {
		if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
			t.Fatalf("runReviewPassAt 第 1 次: %v", err)
		}
	})
	if strings.Contains(first, "复审") {
		t.Errorf(`第 1 轮盖章不应出现复审提示（尚无修复发生），got: %q`, first)
	}

	repeat := captureStdout(t, func() {
		if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
			t.Fatalf("runReviewPassAt 无变更重盖: %v", err)
		}
	})
	if strings.Contains(repeat, "复审") {
		t.Errorf(`同状态重复盖章无需确认、应静默，got: %q`, repeat)
	}

	// 修复 + 提交 → 内容增量。换人必须被拒：连续性要求同一个评审者承接。
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() { println(1) }\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `fix: apply review findings`)
	if err := runReviewPassAt(dir, ref, "", "rev-2"); err == nil {
		t.Fatal("已绑定 rev-1 时，rev-2 复审必须被拒绝（评审者连续性）")
	} else if !strings.Contains(err.Error(), "rev-1") || !strings.Contains(err.Error(), "rotate-reviewer") {
		t.Errorf("拒绝文案须指明已绑定的 reviewer 与 --rotate-reviewer 出口，got: %v", err)
	}
	if st, err := taskpipeline.LoadTaskState(dir, ref); err != nil || len(st.ReviewRounds) != 2 {
		t.Fatalf("被拒绝的盖章不得追加 ReviewRound, err=%v rounds=%v", err, st)
	}

	// 同一 reviewer 复审变更后的 diff → 放行，记 WARN 级 re-review 审计。
	if err := runReviewPassAt(dir, ref, "复审结论：修复正确，无新发现", "rev-1"); err != nil {
		t.Fatalf("同一 reviewer 复审应放行（连续性）: %v", err)
	}
	entries, err := checklog.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	var last *checklog.Entry
	for i := range entries {
		if entries[i].Check == checklog.CheckReviewPass && entries[i].TaskRef == ref {
			last = &entries[i]
		}
	}
	if last == nil || last.Level != checklog.LevelWarn || !strings.Contains(last.Detail, "re-review") {
		t.Errorf("同一 reviewer 的复审须记 WARN re-review 审计, got %+v", last)
	}
	if !strings.Contains(last.Detail, "reviewer=rev-1") {
		t.Errorf("checklog 应记录评审者 id, got %q", last.Detail)
	}

	// id 归一化：空白/大小写变体只是 rev-1 本身，不得被当成换人。
	if err := runReviewPassAt(dir, ref, "", " REV-1 "); err != nil {
		t.Fatalf("rev-1 的空白/大小写变体就是同一评审者，应放行: %v", err)
	}

	// 工作区增量（未提交）同样由同一 reviewer 承接；换人仍拒。
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() { println(2) }\n"), 0644)
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf("工作区增量由同一 reviewer 复审应放行: %v", err)
	}
	if err := runReviewPassAt(dir, ref, "", "rev-3"); err == nil {
		t.Fatal("换人在未声明 --rotate-reviewer 时不得放行")
	}

	// 非源码增量：只 amend commit message（内容不变）→ 静默放行。
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `fix: workdir fix`)
	runGit(t, dir, `commit`, `--amend`, `-m`, `fix: workdir fix (message only)`)
	silent := captureStdout(t, func() {
		if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
			t.Fatalf("仅 commit message 变更（内容不变）不应要求确认: %v", err)
		}
	})
	if strings.Contains(silent, "复审") || strings.Contains(silent, "self-refresh") {
		t.Errorf("非源码变更（amend message）应静默放行，got: %q", silent)
	}

	// 显式换人 + 理由：放行并更新绑定；之后旧 id 被拒。
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() { println(4) }\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `fix: second real change`)
	if err := runReviewPassAtOpts(dir, ref, "", "rev-3", reviewOptions{Rotate: true, Reason: "原评审者上下文已满", CriteriaReviewed: intPtr(0)}); err != nil {
		t.Fatalf("显式换人应放行: %v", err)
	}
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err == nil {
		t.Fatal("换人后旧 reviewer 不得再盖章（连续性跟随绑定）")
	}
	if st, err := taskpipeline.LoadTaskState(dir, ref); err != nil || st.Agents["code-review"] != "rev-3" {
		t.Fatalf("换人后角色绑定应更新为 rev-3, got %+v err=%v", st.Agents, err)
	}
}

// TestRunReviewPassAt_ExplicitRef 钉住 `forge review pass --ref` 路径：显式 ref
// 直接加载该任务（绕过活跃任务检测——常见场景是给另一个 session 起的任务补标
// review）并持久化 ReviewPassed。不存在的 ref 必须报错，且不得回落分支 stamp
// 分支——agent 指明任务时静默标分支等于标错对象。
func TestRunReviewPassAt_ExplicitRef(t *testing.T) {
	dir := t.TempDir()
	const ref = `feat/explicit-ref`
	state := &taskpipeline.TaskState{TaskRef: ref, Branch: `feat/explicit-ref`}
	if err := taskpipeline.SaveTaskState(dir, state); err != nil {
		t.Fatal(err)
	}

	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf("runReviewPassAt(--ref): %v", err)
	}
	reloaded, err := taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.ReviewPassed {
		t.Error("显式 ref 的任务应被标记 ReviewPassed=true")
	}

	// 不存在的 ref → 硬报错，不回落 stamp
	if err := runReviewPassAt(dir, `feat/nonexistent`, "", "rev-1"); err == nil {
		t.Fatal("ref 不存在应报错返回（不回落分支 stamp 分支）")
	}
}

// TestRunReviewPassAt_RecordsRounds 钉住返工度量原料：每次 `forge review pass` 既向
// task state 追加一条 ReviewRound，也落一条 checklog review-pass 条目（detail 带轮次
// 号）——审查-返工循环事后可完整重建，而非只剩最后一次快照。
func TestRunReviewPassAt_RecordsRounds(t *testing.T) {
	dir := t.TempDir()
	const ref = `feat/rework-rounds`
	state := &taskpipeline.TaskState{TaskRef: ref, Branch: `feat/rework-rounds`}
	if err := taskpipeline.SaveTaskState(dir, state); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
			t.Fatalf("runReviewPassAt 第 %d 次: %v", i+1, err)
		}
	}

	reloaded, err := taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.ReviewRounds) != 2 {
		t.Fatalf(`两次 pass 应落 2 条 ReviewRound, got %d`, len(reloaded.ReviewRounds))
	}

	entries, err := checklog.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	rounds := 0
	for _, e := range entries {
		if e.Check == checklog.CheckReviewPass && e.TaskRef == ref {
			rounds++
			if !strings.Contains(e.Detail, "review round") {
				t.Errorf(`review-pass detail 应带轮次号: %q`, e.Detail)
			}
		}
	}
	if rounds != 2 {
		t.Errorf(`checklog 应有 2 条 review-pass 条目, got %d`, rounds)
	}
}

// TestReviewRefFlagsRegistered 钉住三个 review 子命令的 --ref flag 注册（pass 是
// 主目标；gate/status 有同样的活跃任务检测局限，为一致性一并加）。
func TestReviewRefFlagsRegistered(t *testing.T) {
	for name, cmd := range map[string]*cobra.Command{
		"pass":   reviewPassCmd,
		"gate":   reviewGateCmd,
		"status": reviewStatusCmd,
	} {
		if cmd.Flags().Lookup("ref") == nil {
			t.Errorf("review %s 应注册 --ref flag", name)
		}
	}
}

// TestRunReviewPassAt_Note 钉住 `forge review pass --note`（usage 日志缺口：agent 想
// 在 pass 时留审查结论文本却撞 unknown flag）。note 须落到两个审计面：追加的
// ReviewRound（task state）与 checklog review-pass 条目 detail。空 note 保持旧形状。
func TestRunReviewPassAt_Note(t *testing.T) {
	dir := t.TempDir()
	const ref = `feat/review-note`
	state := &taskpipeline.TaskState{TaskRef: ref, Branch: `feat/review-note`}
	if err := taskpipeline.SaveTaskState(dir, state); err != nil {
		t.Fatal(err)
	}

	if err := runReviewPassAt(dir, ref, "审查结论：双轨无发现，快照一致", "rev-1"); err != nil {
		t.Fatalf("runReviewPassAt --note: %v", err)
	}

	reloaded, err := taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.ReviewRounds) != 1 {
		t.Fatalf(`一次 pass 应落 1 条 ReviewRound, got %d`, len(reloaded.ReviewRounds))
	}
	if reloaded.ReviewRounds[0].Note != "审查结论：双轨无发现，快照一致" {
		t.Errorf(`ReviewRound.Note 未持久化, got %q`, reloaded.ReviewRounds[0].Note)
	}

	entries, err := checklog.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Check == checklog.CheckReviewPass && e.TaskRef == ref {
			found = true
			if !strings.Contains(e.Detail, "note: 审查结论：双轨无发现") {
				t.Errorf(`checklog review-pass detail 应带 note: %q`, e.Detail)
			}
		}
	}
	if !found {
		t.Fatal(`checklog 缺 review-pass 条目`)
	}

	// 空 note：ReviewRound.Note 保持空、detail 保持旧形状（无 "note:" 后缀）——
	// 绝大多数不带 flag 的 pass 不留噪声。
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf("runReviewPassAt 空 note: %v", err)
	}
	reloaded, err = taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ReviewRounds[1].Note != "" {
		t.Errorf(`空 note 的 ReviewRound.Note 应为空, got %q`, reloaded.ReviewRounds[1].Note)
	}
	entries, _ = checklog.LoadAll(dir)
	var last *checklog.Entry
	for i := range entries {
		if entries[i].Check == checklog.CheckReviewPass && entries[i].TaskRef == ref {
			last = &entries[i]
		}
	}
	if last == nil || strings.Contains(last.Detail, "note:") {
		t.Errorf(`空 note 的 detail 不应带 note 后缀, got %+v`, last)
	}
}

// TestReviewPassNoteFlagRegistered 钉住 review pass 的 --note flag 注册。
func TestReviewPassNoteFlagRegistered(t *testing.T) {
	if reviewPassCmd.Flags().Lookup("note") == nil {
		t.Error("review pass 应注册 --note flag")
	}
}

// TestRenderReviewStatus_ExplicitRef 钉住 status 侧的 --ref 契约：显式 ref 在无
// 活跃任务上下文时也能渲染该任务的状态。
func TestRenderReviewStatus_ExplicitRef(t *testing.T) {
	dir := t.TempDir()
	const ref = `feat/status-ref`
	state := &taskpipeline.TaskState{TaskRef: ref, Branch: `feat/status-ref`}
	if err := taskpipeline.SaveTaskState(dir, state); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() {
		if err := renderReviewStatus(dir, ref); err != nil {
			t.Fatalf("renderReviewStatus(--ref): %v", err)
		}
	})
	if !strings.Contains(out, ref) {
		t.Errorf("status 输出应包含任务 ref %q，got: %q", ref, out)
	}

	if err := renderReviewStatus(dir, `feat/nonexistent`); err == nil {
		t.Fatal("status 的 ref 不存在应报错返回")
	}
}

// TestRunReviewPassAt_BaselineUnreachableRequiresNewReviewer 钉住
// review-ruthless-5 P1：上次审查基线 commit 不可达（amend/rebase+gc 改写历史）
// 时，同一 reviewer 的裸重盖章必须被拒——否则「审后改码 + 改写历史 + 再 --pass」
// 能重置基线而不复审。换一个新的 reviewer 复审当前 diff 才允许，并记 WARN 级
// baseline-unreachable 审计。
func TestReviewContinuity_BaselineUnreachableRequiresRotation(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)

	const ref = `feat/unreachable-base`
	state := &taskpipeline.TaskState{TaskRef: ref, Branch: ref}
	if err := taskpipeline.SaveTaskState(dir, state); err != nil {
		t.Fatal(err)
	}

	// 首次盖章建立真实基线。
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf("首次盖章: %v", err)
	}

	// 把 state 里的基线改写成一个从不存在的 commit——模拟对象被改写掉的基线
	// （比 reflog expire + gc 让真实 commit 不可达更省事、更确定）。
	st, err := taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	st.ReviewedHeadCommit = `deadbeefdeadbeefdeadbeefdeadbeefdeadbeef`
	if err := taskpipeline.SaveTaskState(dir, st); err != nil {
		t.Fatal(err)
	}

	// 同一 reviewer 裸重盖章：必须拒绝，且不落章。
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err == nil {
		t.Fatal("基线不可达时同一 reviewer 裸重盖章应被拒绝")
	} else if !strings.Contains(err.Error(), "不可达") || !strings.Contains(err.Error(), "--reviewer") {
		t.Errorf("拒绝文案应说明基线不可达并要求新 reviewer, got: %v", err)
	} else if !strings.Contains(err.Error(), review.ReReviewGuidance) {
		// 文案单一真相源：拒绝信息必须带上 review.ReReviewGuidance，
		// 否则改一处漏一处（review-rfe-1 P3-e 实证过这条断言被删）。
		t.Errorf("拒绝文案应含 review.ReReviewGuidance, got: %v", err)
	}
	st, err = taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	if st.ReviewedHeadCommit != `deadbeefdeadbeefdeadbeefdeadbeefdeadbeef` {
		t.Errorf("拒绝时不得改写审查基线, got %s", st.ReviewedHeadCommit)
	}

	// 历史被改写是异常路径：换人必须显式 `--rotate-reviewer --reason` 留痕。
	if err := runReviewPassAt(dir, ref, "", "rev-2"); err == nil {
		t.Fatal("基线不可达时，未声明 --rotate-reviewer 的新 reviewer 不得重盖")
	} else if !strings.Contains(err.Error(), "rotate-reviewer") {
		t.Errorf("拒绝文案应指明 --rotate-reviewer --reason, got: %v", err)
	}
	if err := runReviewPassAtOpts(dir, ref, "", "rev-2", reviewOptions{Rotate: true, CriteriaReviewed: intPtr(0)}); err == nil {
		t.Fatal("--rotate-reviewer 缺 --reason 必须被拒绝")
	}
	if err := runReviewPassAtOpts(dir, ref, "", "rev-2", reviewOptions{Rotate: true, Reason: "基线被 amend+gc 改写，重审当前 diff", CriteriaReviewed: intPtr(0)}); err != nil {
		t.Fatalf("显式换人应可重盖基线: %v", err)
	}
	entries, err := checklog.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	var last *checklog.Entry
	for i := range entries {
		if entries[i].Check == checklog.CheckReviewPass && entries[i].TaskRef == ref {
			last = &entries[i]
		}
	}
	if last == nil {
		t.Fatal("缺 review-pass 条目")
	}
	if last.Level != checklog.LevelWarn || !strings.Contains(last.Detail, "baseline-unreachable") {
		t.Errorf("新 reviewer 重盖须记 WARN 级 baseline-unreachable 审计, got level=%s detail=%q", last.Level, last.Detail)
	}
}

// TestRunReviewPassAt_NonTaskRecordsChecklog 钉住非 task 审计修复（2026-08 评审
// 可观测性）：此前非 task 流程的 `forge review pass` 只写分支戳——而戳按分支
// 原子覆写，盖章历史不可回溯（1 分钟的 rubber-stamp 与正常 9-11 分钟的审查无从
// 区分）。现在 checklog 落一条 CheckReviewPass 条目，带分支 + diff 指纹上下文
// 与 --note 文本，与 task 模式条目同属 observation 类。
func TestRunReviewPassAt_NonTaskRecordsChecklog(t *testing.T) {
	t.Setenv("FORGE_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)
	// 未提交源码变更 → 本次盖章绑定非空 diff 指纹。
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() { println(1) }\n"), 0644)

	captureStdout(t, func() {
		if err := runReviewPassAt(dir, "", "复审结论：非 task 审查，双轨无发现", "rev-1"); err != nil {
			t.Fatalf("runReviewPassAt 非 task 模式: %v", err)
		}
	})

	entries, err := checklog.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	var rec *checklog.Entry
	for i := range entries {
		if entries[i].Check == checklog.CheckReviewPass {
			rec = &entries[i]
		}
	}
	if rec == nil {
		t.Fatal("非 task 模式 review-pass 应落 checklog（此前只有 task 分支记录）")
	}
	if !rec.Passed || !rec.Checked {
		t.Errorf("条目应 Passed=true Checked=true: %+v", rec)
	}
	if rec.TaskRef != "" {
		t.Errorf("非 task 模式不应带 TaskRef, got %q", rec.TaskRef)
	}
	if !strings.Contains(rec.Detail, "non-task review passed") {
		t.Errorf("Detail 应标识非 task 盖章: %q", rec.Detail)
	}
	if !strings.Contains(rec.Detail, "branch=") || !strings.Contains(rec.Detail, "diff=") {
		t.Errorf("Detail 应带 branch 与 diff 指纹上下文: %q", rec.Detail)
	}
	if !strings.Contains(rec.Detail, "note: 复审结论：非 task 审查，双轨无发现") {
		t.Errorf("Detail 应含 --note 文本: %q", rec.Detail)
	}
}

// TestReviewTestTouchedFilesAndStamp（oracle-pipeline 阶段三）：任务窗口内的
// 测试文件变更被点名（跨语言形态），review pass 时落 test-diff 观察行——
// 「修测试使过」的披露数据面。
func TestReviewTestTouchedFilesAndStamp(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)
	const ref = `feat/testdiff`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{TaskRef: ref, Branch: ref}); err != nil {
		t.Fatal(err)
	}
	// 任务窗口内（untracked）：一个 Go 测试文件 + 一个 TS 测试文件 + 一个生产文件。
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("solver_test.go", "package main\n\nimport \"testing\"\n\nfunc TestSolve(t *testing.T) {}\n")
	write("widget.spec.ts", "it('works', () => {});\n")
	write("impl.go", "package main\n\nfunc F() {}\n")
	st, err := taskpipeline.LoadTaskState(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	touched := reviewTestTouchedFiles(dir, st, "") // 首轮审查：无旧基线，回落任务窗口
	if len(touched) != 2 {
		t.Fatalf(`应点名 2 个测试文件（Go+TS），got %v`, touched)
	}
	// review pass → checklog 落 test-diff 观察行（Meta files）。
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf(`review pass: %v`, err)
	}
	found := false
	entries, _ := checklog.LoadForTask(dir, ref)
	for _, e := range entries {
		if e.Check == checkTestDiff {
			found = true
			if !strings.Contains(e.Meta["files"], "solver_test.go") || !strings.Contains(e.Meta["files"], "widget.spec.ts") {
				t.Errorf(`Meta files 应含两个测试文件: %v`, e.Meta)
			}
		}
	}
	if !found {
		t.Fatal(`review pass 后应落 test-diff 观察行`)
	}
}

// TestReviewTestDiff_SilentWhenNoTestChanges（阶段三审查 P2-9）：无测试文件
// 变更时不落 test-diff 行——观察行的静默半边也要钉，防误报漂移。
func TestReviewTestDiff_SilentWhenNoTestChanges(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)
	const ref = `feat/notestdiff`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{TaskRef: ref, Branch: ref}); err != nil {
		t.Fatal(err)
	}
	// 只有生产文件变更（untracked），无测试文件。
	if err := os.WriteFile(filepath.Join(dir, `impl.go`), []byte("package main\n\nfunc G() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf(`review pass: %v`, err)
	}
	entries, _ := checklog.LoadForTask(dir, ref)
	for _, e := range entries {
		if e.Check == checkTestDiff {
			t.Fatalf(`无测试变更不应落 test-diff 行: %+v`, e)
		}
	}
}

// TestReviewTestDiff_CommittedFormCaught（阶段三复审 P2-3 返工钉）：commit-
// then-review 主形态——测试文件【已提交】、工作树干净，二轮盖章（旧基线存在）
// 时 test-diff 行仍必须落：盖章前捕获的旧基线让已提交变更可见。修复前该形态
// 整段漏报（盖章后读基线=当前 HEAD，diff 只剩工作树）。
func TestReviewTestDiff_CommittedFormCaught(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)
	const ref = `feat/committed-diff`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{TaskRef: ref, Branch: ref}); err != nil {
		t.Fatal(err)
	}
	// 首轮盖章（建立基线；此时无测试变更）。
	if err := runReviewPassAt(dir, ref, "", "rev-1"); err != nil {
		t.Fatalf(`首轮盖章: %v`, err)
	}
	// 「修测试使过」主形态：弱化测试【已提交】，工作树干净。
	os.WriteFile(filepath.Join(dir, `main_test.go`), []byte("package main\n\nimport \"testing\"\n\nfunc TestW(t *testing.T) { _ = 1 }\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `weaken test`)
	// 二轮盖章（有旧基线 → 连续性下由同一 reviewer 承接）。
	if err := runReviewPassAt(dir, ref, "复审：测试变更已单独核查", "rev-1"); err != nil {
		t.Fatalf(`二轮盖章: %v`, err)
	}
	found := false
	entries, _ := checklog.LoadForTask(dir, ref)
	for _, e := range entries {
		if e.Check == checkTestDiff {
			found = true
		}
	}
	if !found {
		t.Fatal(`已提交形态的测试变更在二轮盖章必须落 test-diff 行（P2-3 回归钉）`)
	}
}

// TestReviewIndependence_RejectsImplementer：评审者不能是实现者本人——同 id 自批在
// 旧机制里只被「必须换新 reviewer」间接挡住；现在复审允许复用同一 reviewer（为了收敛），
// 独立性必须由「实现者 ≠ 评审者」显式校验。
// TestReviewIndependence_RequiresReviewerWhenImplementerSet：登记了实现者却不指定
// 评审者时，实现者一条 `forge review pass` 就能自批，交付单还会写「独立」——
// 必须拒绝并要求显式 --reviewer（review-rfe-1 P1-a）。
func TestReviewIndependence_RequiresReviewerWhenImplementerSet(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)

	const ref = `feat/independence-noreviewer`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{
		TaskRef:     ref,
		Branch:      ref,
		Implementer: "impl-agent-9",
	}); err != nil {
		t.Fatal(err)
	}

	err := runReviewPassAt(dir, ref, "", "")
	if err == nil || !strings.Contains(err.Error(), "--reviewer") {
		t.Fatalf("登记了实现者时未指定评审者必须被拒, got %v", err)
	}
	if err := runReviewPassAt(dir, ref, "", "review-agent-9"); err != nil {
		t.Fatalf("指定独立评审者应放行: %v", err)
	}
}

func TestReviewIndependence_RejectsImplementer(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, `init`)
	runGit(t, dir, `config`, `user.email`, `test@test.com`)
	runGit(t, dir, `config`, `user.name`, `Test`)
	os.WriteFile(filepath.Join(dir, `main.go`), []byte("package main\n\nfunc main() {}\n"), 0644)
	runGit(t, dir, `add`, `.`)
	runGit(t, dir, `commit`, `-m`, `initial`)

	const ref = `feat/independence`
	if err := taskpipeline.SaveTaskState(dir, &taskpipeline.TaskState{
		TaskRef:     ref,
		Branch:      ref,
		Implementer: "impl-agent-1",
	}); err != nil {
		t.Fatal(err)
	}

	err := runReviewPassAt(dir, ref, "", "impl-agent-1")
	if err == nil || !strings.Contains(err.Error(), "实现者") {
		t.Fatalf("实现者自批必须被拒, got %v", err)
	}
	if err := runReviewPassAt(dir, ref, "", "review-agent-2"); err != nil {
		t.Fatalf("独立评审者应放行: %v", err)
	}
}
