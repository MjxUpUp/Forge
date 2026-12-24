package tasktypes

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestArtifactApprovalAndOverridesSerialization 钉住产物链新键的序列化承诺面
// （schema 键只增不删的 golden 棘轮依赖这些字段落盘）：artifact_approvals 嵌套键
// 与 overrides.acceptance_gate 必须出现；反序列化回读等价（状态文件兼容性）。
func TestArtifactApprovalAndOverridesSerialization(t *testing.T) {
	now := time.Now()
	s := TaskState{
		ArtifactAdvisoryFired: true,
		ArtifactApprovals: map[string]ArtifactApproval{
			"spec": {By: "human", At: now, Hash: "abc123"},
		},
		Overrides: TaskOverrides{AcceptanceGate: "disable"},
	}
	data, err := json.Marshal(&s)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, key := range []string{
		`"artifact_advisory_fired"`,
		`"artifact_approvals"`,
		`"artifact_approvals"."spec"`, // map 键也是承诺面（seed 填满纪律）
		`"overrides"."acceptance_gate"`,
	} {
		if !jsonPathPresent(data, key) {
			t.Errorf("序列化面缺键 %s: %s", key, data)
		}
	}
	var back TaskState
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !back.ArtifactAdvisoryFired || back.Overrides.AcceptanceGate != "disable" {
		t.Errorf("回读不等价: %+v", back)
	}
	apr, ok := back.ArtifactApprovals["spec"]
	if !ok || apr.By != "human" || apr.Hash != "abc123" {
		t.Errorf("审批回读不等价: %+v", back.ArtifactApprovals)
	}
}

// jsonPathPresent 在序列化字节里做扁平键存在性检查（"a"."b" 表示相邻出现）。
func jsonPathPresent(data []byte, path string) bool {
	parts := splitPath(path)
	idx := 0
	for _, p := range parts {
		at := indexOfFrom(data, p, idx)
		if at < 0 {
			return false
		}
		idx = at + len(p)
	}
	return true
}

func splitPath(p string) []string {
	var out []string
	start := 0
	for i := 0; i < len(p); i++ {
		if p[i] == '.' && (i == 0 || p[i-1] != '\\') {
			out = append(out, p[start:i])
			start = i + 1
		}
	}
	return append(out, p[start:])
}

func indexOfFrom(data []byte, sub string, from int) int {
	s := string(data)
	for i := from; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestDocReview_SecondScoreRoundTrip 钉住 P1-A 审查修复：SecondScore 无
// omitempty——0 是合法分，Marshal 后必须保留（否则 SecondReviewer 非空而
// 分数消失，磁盘记录退化成 CLI 成对校验要拦的半份双评）。
func TestDocReview_SecondScoreRoundTrip(t *testing.T) {
	dr := DocReview{SecondReviewer: "judge-b", SecondScore: 0}
	data, err := json.Marshal(dr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"second_score":0`) {
		t.Fatalf("second_score 0 被 JSON 丢弃: %s", data)
	}
	var back DocReview
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.SecondReviewer != "judge-b" || back.SecondScore != 0 {
		t.Fatalf("round trip 失真: %+v", back)
	}
	// 旧记录（两字段皆缺）反序列化为零值 = 未双评，行为不变。
	var old DocReview
	if err := json.Unmarshal([]byte(`{"passed":true}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.SecondReviewer != "" || old.SecondScore != 0 {
		t.Fatalf("旧记录应零值: %+v", old)
	}
}

// TestDocReviewSelfReviewRoundTrip（价-1b）：SelfReview 字段的序列化往返
// ——true 落 JSON、false 被 omitempty 省略（旧记录行为不变）。
func TestDocReviewSelfReviewRoundTrip(t *testing.T) {
	on := DocReview{Passed: true, RubricScore: 90, SelfReview: true}
	body, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"self_review":true`) {
		t.Fatalf("SelfReview=true 应落 JSON: %s", body)
	}
	var back DocReview
	if err := json.Unmarshal(body, &back); err != nil || !back.SelfReview {
		t.Fatalf("往返丢失 SelfReview: %+v err=%v", back, err)
	}
	off := DocReview{Passed: true, RubricScore: 90}
	body2, _ := json.Marshal(off)
	if strings.Contains(string(body2), "self_review") {
		t.Fatalf("false 应被 omitempty 省略（旧记录字节不变）: %s", body2)
	}
}

// TestDesignTierRankAndSerialization 钉住方案档位（design-stage-hardening D4）：
// none < mini < full 的序关系是分档路由「取较高者」的唯一依据；未知值 -1；
// design_tier / plan_scope_source / traces / checked 是只增的序列化承诺面。
func TestDesignTierRankAndSerialization(t *testing.T) {
	if !(DesignTierRank(DesignTierNone) < DesignTierRank(DesignTierMini) && DesignTierRank(DesignTierMini) < DesignTierRank(DesignTierFull)) {
		t.Fatal("档位序必须 none < mini < full")
	}
	for _, bad := range []string{"", "huge", "MINI"} {
		if DesignTierRank(bad) != -1 {
			t.Errorf("未知档位 %q 应返回 -1", bad)
		}
	}
	s := TaskState{
		PlanScopeSource: "design",
		DesignTier:      &DesignTierDecision{Declared: "none", Derived: "full", Final: "none", Reason: "夹具", Triggers: []string{"auth: a/auth/x.go"}},
		Acceptance:      []AcceptanceCriterion{{Run: "true", Traces: []string{"REQ-1"}}},
		ArtifactApprovals: map[string]ArtifactApproval{
			"design": {By: "h", Hash: "x", Checked: []string{"高危步骤"}},
		},
	}
	data, err := json.Marshal(&s)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"plan_scope_source":"design"`, `"design_tier"`, `"final":"none"`, `"triggers"`, `"traces":["REQ-1"]`, `"checked":["高危步骤"]`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("序列化缺 %s", key)
		}
	}
	var back TaskState
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.DesignTier == nil || back.DesignTier.Reason != "夹具" || back.ArtifactApprovals["design"].Checked[0] != "高危步骤" {
		t.Fatalf("回读不等价: %+v", back)
	}
	empty, _ := json.Marshal(&TaskState{})
	for _, key := range []string{"design_tier", "plan_scope_source", "traces", "checked"} {
		if strings.Contains(string(empty), key) {
			t.Errorf("零值不应落 %s（omitempty，存量 state 逐字节兼容）", key)
		}
	}
}

// TestArtifactRefSourceRoundTrip pins that Source is omitted when empty (old state files stay byte-compatible) and round-trips when set.
//
// TestArtifactRefSourceRoundTrip 钉住 Source 为空时不序列化（旧状态文件逐字节兼容），有值时往返不丢。
func TestArtifactRefSourceRoundTrip(t *testing.T) {
	old, err := json.Marshal(ArtifactRef{Path: "specs/x/spec.md", Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(old), "source") {
		t.Fatalf("empty Source must be omitted, got %s", old)
	}
	data, err := json.Marshal(ArtifactRef{Path: "specs/x/spec.md", Hash: "abc", Source: "docs/surveys/x.md"})
	if err != nil {
		t.Fatal(err)
	}
	var back ArtifactRef
	if err := json.Unmarshal(data, &back); err != nil || back.Source != "docs/surveys/x.md" {
		t.Fatalf("Source must round-trip, got %+v (%v)", back, err)
	}
}

// 旧版本写出的任务状态里带着这些 overrides 键。任务状态带有签名，签名是对这个结构体
// 序列化后的字节计算的：如果某个字段被删掉，旧文件解码后那个键就没了，重新编码的
// 字节与签名对不上，forge 会把一个没被改过的文件报成「在 forge 之外被修改」。
//
// 对应的检查已经删除、命令行也不再接受这些开关，所以字段以「已废弃」的形式保留——
// 它们唯一的用处就是让旧文件的签名能对上。这条测试守住这一点：已废弃的键必须能原样
// 往返，并且与原始字节逐字一致。
func TestTaskOverrides_DeprecatedKeysRoundTripForSignature(t *testing.T) {
	// 这是旧版本实际写出的字节：omitempty 省掉了空值字段，只留下被设置过的键。
	oldFile := []byte(`{"skill_decisions":"disable","test_coverage":"disable","doc_gate":"disable","artifact_chain":"disable"}`)

	var o TaskOverrides
	if err := json.Unmarshal(oldFile, &o); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if o.SkillDecisions != "disable" || o.TestCoverage != "disable" || o.DocGate != "disable" || o.ArtifactChain != "disable" {
		t.Fatalf("四个已废弃的键都必须仍然能读出来（否则签名对不上），got %+v", o)
	}
	back, err := json.Marshal(&o)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	// 签名校验比较的是字节，所以要求逐字一致，而不只是「等价」。
	if string(back) != string(oldFile) {
		t.Fatalf("已废弃的键必须原样往返，否则旧任务状态的签名校验会失败：\n 得到 %s\n 原文 %s", back, oldFile)
	}
}
