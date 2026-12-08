// 文件职责：测试认证控制器的辅助函数（如审计日志 user_id 的 UTF-8 安全截断）。
package sysauth

import (
	"strings"
	"testing"
)

// TestTruncateRunes 验证审计 user_id 按 UTF-8 字符安全截断至 <=50 字符，不破坏多字节中文。
func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("superadmin", 50); got != "superadmin" {
		t.Fatalf("短串不应被修改: %q", got)
	}
	longASCII := strings.Repeat("a", 80)
	if got := truncateRunes(longASCII, 50); len(got) != 50 {
		t.Fatalf("期望截断至 50 字节，实际 %d", len(got))
	}
	longCN := strings.Repeat("中", 60)
	if got := truncateRunes(longCN, 50); len([]rune(got)) != 50 {
		t.Fatalf("期望截断至 50 个汉字，实际 %d", len([]rune(got)))
	}
}
