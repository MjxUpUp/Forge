package agentproto_test

import (
	"os"
	"strings"
	"testing"

	"github.com/MjxUpUp/Forge/internal/agentproto"
	_ "github.com/MjxUpUp/Forge/internal/cli" // init 注册 rootCmd 回调（与 docsconsistency 同款破循环）
	"github.com/MjxUpUp/Forge/internal/docsconsistency"
)

// tree 从运行中的命令树取面（与 compat snapshot 面 1 同源）。
func tree(t *testing.T) []agentproto.Command {
	t.Helper()
	root := docsconsistency.CommandTree()
	if root == nil {
		t.Fatal("docsconsistency.CommandTree() 为 nil——cli 的 init 未注册命令树")
	}
	out := agentproto.FromCobra(root)
	if len(out) < 50 {
		t.Fatalf("命令树只有 %d 条命令，明显没走通", len(out))
	}
	return out
}

// 生成物必须确定性：同一命令树渲染两次逐字节相同，否则每次同步都制造 diff。
func TestRenderDeterministic(t *testing.T) {
	cmds := tree(t)
	a, err := agentproto.RenderAppendix(cmds)
	if err != nil {
		t.Fatalf("RenderAppendix: %v", err)
	}
	b, err := agentproto.RenderAppendix(cmds)
	if err != nil {
		t.Fatalf("RenderAppendix: %v", err)
	}
	if a != b {
		t.Fatal("两次渲染结果不同——附录不是确定性的")
	}
	if !strings.HasPrefix(a, agentproto.AppendixTitle) {
		t.Fatalf("附录标题不对：%q", a)
	}
	if n := strings.Count(a, "- `forge "); n < 10 {
		t.Fatalf("附录只列出 %d 条命令，注解表可能被清空了", n)
	}
	stamped := agentproto.Stamp(a, "9.9.9")
	if !strings.HasPrefix(stamped, agentproto.ProtoOpen+"9.9.9 ") {
		t.Fatalf("Stamp 没有把 proto 行放块首：%q", stamped)
	}
	if agentproto.Stamp(stamped, "9.9.9") != stamped {
		t.Fatal("Stamp 不幂等：同一正文重复 Stamp 结果变化")
	}
	v, sha, ok := agentproto.ParseProto(stamped)
	if !ok || v != "9.9.9" || len(sha) != 12 {
		t.Fatalf("ParseProto 读不回刚写的块头：v=%q sha=%q ok=%v", v, sha, ok)
	}
}

// 注解表与命令树必须双向对齐：注解指向的命令不存在时 agent 会被指向一条死路。
func TestAnnotationsMatchTree(t *testing.T) {
	cmds := tree(t)
	if _, err := agentproto.RenderAppendix(cmds); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, c := range cmds {
		known[c.Path] = true
	}
	for p, note := range agentproto.Annotations {
		if !known[p] {
			t.Errorf("注解指向的命令不在树里：forge %s（%s）", p, note)
		}
		if strings.TrimSpace(note) == "" {
			t.Errorf("命令 %s 的注解为空", p)
		}
	}
}

// 协议散文里提到的每条命令都必须还在树里：这是 A 批真正要防的漂移。
func TestTemplateHasNoDeadCommand(t *testing.T) {
	raw, err := os.ReadFile("../../internal/change/templates/agents-protocol.md")
	if err != nil {
		t.Fatalf("读协议模板: %v", err)
	}
	issues := agentproto.Check(tree(t), string(raw))
	if len(issues) > 0 {
		t.Fatalf("协议散文引用了不存在的命令/flag（%d 处）：\n  %s", len(issues), strings.Join(issues, "\n  "))
	}
}

// 版本串来自 ldflags，真实形态带空格与括号；块头必须仍是可解析的单 token。
func TestStampNormalizesVersion(t *testing.T) {
	body := agentproto.Stamp("## 命令面（生成）", "v3.0.1-1-gabc123 (commit: deadbeef, built: 2026-11-23T10:39:17Z)")
	v, sha, ok := agentproto.ParseProto(body)
	if !ok {
		t.Fatalf("块头解析不回来：%q", body[:80])
	}
	if v != "v3.0.1-1-gabc123" {
		t.Fatalf("版本没有归一成单 token：%q", v)
	}
	if len(sha) != 12 {
		t.Fatalf("sha 长度不对：%q", sha)
	}
	if got := agentproto.Stamp(body, "v3.0.1-1-gabc123"); got != body {
		t.Fatal("归一后的版本与短版本不是同一个块头——幂等断裂")
	}
}

// 中文标点紧贴命令是散文的常态；剥不掉尾部标点就会造出幻影命令假警报。
func TestCheckIgnoresTrailingPunctuation(t *testing.T) {
	cmds := []agentproto.Command{{Path: "change"}, {Path: "change agents"}, {Path: "change phase"}}
	prose := "先跑 forge change agents，再跑 forge change phase。"
	if issues := agentproto.Check(cmds, prose); len(issues) != 0 {
		t.Fatalf("标点被当成命令的一部分：%v", issues)
	}
}

// 真幻影仍必须被抓住——上一修的是误报，不是把检查关掉。
func TestCheckStillCatchesPhantomCommand(t *testing.T) {
	cmds := []agentproto.Command{{Path: "change"}, {Path: "change agents"}}
	// 整条命令被删（forge hook … 是 forge 1.88 删掉的面）必须报出来。
	if issues := agentproto.Check(cmds, "先跑 forge hook install，再继续"); len(issues) == 0 {
		t.Fatal("已删命令没有被抓住")
	}
}

// 已知边界：父命令还在、只改了子命令名的引用不报（参数与子命令不可区分）。
// 这个测试是边界声明，不是期望——它红了说明有人把检查做宽了，需要同时说明误报怎么控。
func TestCheckKnownGapSubcommandRename(t *testing.T) {
	cmds := []agentproto.Command{{Path: "task"}, {Path: "task gate"}}
	if issues := agentproto.Check(cmds, "跑 forge task gaet 试试"); len(issues) != 0 {
		t.Fatalf("边界变了：现在是 %v", issues)
	}
}

// 只接受子命令的父命令（自己不可运行）后面，位置上只能是子命令名，不会是参数——这是
// Check 原有边界之内的一个无歧义情形。可运行的命令后面可能是位置参数，仍然不报。
// 实际例子：docs/design/compat-commitments.md 曾三处写 `forge compat check`，
// 而 forge compat 只有 snapshot 与 report 两个子命令。
func TestCheckCatchesPhantomSubcommandOfParentOnlyCommand(t *testing.T) {
	cmds := []agentproto.Command{{Path: "compat", SubcommandsOnly: true}, {Path: "compat snapshot"}, {Path: "compat report", Flags: []string{"base"}}}
	issues := agentproto.Check(cmds, "机械执法点：`forge compat snapshot` / `forge compat check`")
	if len(issues) != 1 {
		t.Fatalf("应恰好报出 forge compat check 这一处幻影子命令，得到 %d 处：%v", len(issues), issues)
	}
	if !strings.Contains(issues[0], "compat check") {
		t.Fatalf("报出的不是 forge compat check：%q", issues[0])
	}
	// 写对了的引用不报。
	for _, ok := range []string{"`forge compat snapshot` / `forge compat report --base <ref>`", "`forge compat snapshot`"} {
		if issues := agentproto.Check(cmds, ok); len(issues) != 0 {
			t.Errorf("正确的引用 %q 不应报问题，得到 %v", ok, issues)
		}
	}
}

// 窄规则的边界：只在「只接受子命令」的父命令上判、引用要写在反引号里，
// 且只认纯命令名样式的词。
func TestCheckPhantomSubcommandBoundaries(t *testing.T) {
	cmds := []agentproto.Command{
		{Path: "task", SubcommandsOnly: true}, {Path: "task gate"}, {Path: "task start"},
		{Path: "change", SubcommandsOnly: true}, {Path: "change new"},
		{Path: "version", Flags: []string{"json"}},
	}
	for _, tc := range []struct{ name, prose string }{
		// 可运行的命令后面可能是位置参数，分不清，不报（原有边界）。
		{"可运行的命令后面不报", "跑 `forge version latest` 试试"},
		// 占位符、带数字的词、flag 都不是纯命令名样式。
		{"带数字的参数不报", "`forge task v2`"},
		{"带尖括号的参数不报", "`forge task <子命令>`"},
		{"flag 不报", "`forge version --json`"},
		{"子命令存在时不报", "`forge task gate task-complete`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if issues := agentproto.Check(cmds, tc.prose); len(issues) != 0 {
				t.Errorf("%q 不应报问题，得到 %v", tc.prose, issues)
			}
		})
	}
	// 可运行且没有声明「只接受子命令」的父命令：即使词不在子命令里也不报（原有边界不变）。
	runnable := []agentproto.Command{{Path: "task"}, {Path: "task gate"}}
	if issues := agentproto.Check(runnable, "跑 `forge task gaet` 试试"); len(issues) != 0 {
		t.Errorf("可运行的父命令后面不应判子命令，得到 %v", issues)
	}
}

// 不带反引号的英文散文里，命令后面跟介词很常见（run forge compat to compare …）——那不是
// 子命令，幻影子命令的规则在这里必须不报。这是评审用真实命令树实测出的误报形态：
// 上一版规则没有「引用要写在反引号里」这道门，会报「幻影子命令：forge compat to」。
//
// 只断言幻影子命令这一类：不带反引号的长句里，原有的幻影命令规则本来就会报
// （整条路径不在树里），那是原有行为，不是这条规则的事。
func TestCheckPhantomSubcommandNeedsBackticks(t *testing.T) {
	cmds := []agentproto.Command{{Path: "compat", SubcommandsOnly: true}, {Path: "compat snapshot"}, {Path: "compat report"}}
	for _, prose := range []string{
		"run forge compat to compare the surfaces",
		"see forge change for details",
		"use forge compat with care",
	} {
		for _, is := range agentproto.Check(cmds, prose) {
			if strings.Contains(is, "幻影子命令") {
				t.Errorf("%q 不带反引号，不应报幻影子命令，得到：%s", prose, is)
			}
		}
	}
	// 同样的命令写进反引号里，词又不是子命令——要报。
	if issues := agentproto.Check(cmds, "`forge compat with`"); len(issues) != 1 || !strings.Contains(issues[0], "幻影子命令") {
		t.Errorf("反引号里的 forge compat with 应报幻影子命令，得到 %v", issues)
	}
}

// SubcommandsOnly 必须来自命令定义本身（自己不可运行 = 只接受子命令）。上一条检查靠它
// 区分子命令与位置参数；它填错了整条规则就成了虚设。用真实的命令树核对：
// forge compat 只接受子命令，forge version 可以直接运行。
func TestFromCobraMarksSubcommandsOnly(t *testing.T) {
	byPath := map[string]agentproto.Command{}
	for _, c := range tree(t) {
		byPath[c.Path] = c
	}
	if !byPath["compat"].SubcommandsOnly {
		t.Error("forge compat 自己不可运行、只接受子命令，应标为 SubcommandsOnly")
	}
	for _, p := range []string{"compat snapshot", "compat report", "version"} {
		if byPath[p].SubcommandsOnly {
			t.Errorf("forge %s 可以直接运行，不应标为 SubcommandsOnly", p)
		}
	}
}
