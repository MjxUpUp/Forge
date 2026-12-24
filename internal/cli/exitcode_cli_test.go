package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 退出码契约：门禁/检查的「未通过」结论统一退出 1（与普通错误相同），不再用 2；
// 2 只保留给内部崩溃（panic）。change check 与 docs lint 过去走 errHardExit
// 哨兵 → exit 2，这里钉住它们改为 exit 1，通过时仍为 0。
func TestHardFailureExitsOne(t *testing.T) {
	tmpDir := t.TempDir()
	initProject(t, tmpDir)

	// change check：未归档 change 没有封印证据 → 结论「未通过」。
	if out, _, code := runForge(t, tmpDir, "change", "new", "demo", "--title", "示例"); code != 0 {
		t.Fatalf("change new failed (exit %d): %s", code, out)
	}
	out, _, code := runForge(t, tmpDir, "change", "check")
	if code != 1 {
		t.Errorf("change check 未通过应退出 1，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "证据不成立") {
		t.Errorf("change check 应输出未通过的判词（证明确实走到了结论分支）：\n%s", out)
	}

	// docs lint：硬失败（D1 禁令短语）同样退出 1。
	bad := filepath.Join(tmpDir, "bad.md")
	if err := os.WriteFile(bad, []byte("# bad\n综上所述，这个方案是可行的。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code = runForge(t, tmpDir, "docs", "lint", bad)
	if code != 1 {
		t.Errorf("docs lint 硬失败应退出 1，got %d\n%s", code, out)
	}
	if !strings.Contains(out, "硬失败 1") {
		t.Errorf("docs lint 应输出硬失败判词（证明确实走到了结论分支）：\n%s", out)
	}

	// 对照：通过时仍然退出 0。
	good := filepath.Join(tmpDir, "good.md")
	if err := os.WriteFile(good, []byte("# ok\n内容干净，无禁令短语。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code = runForge(t, tmpDir, "docs", "lint", good)
	if code != 0 {
		t.Errorf("docs lint 通过应退出 0，got %d\n%s", code, out)
	}
}
