package logutils

import (
	"strings"
	"testing"
)

// TestBodyRedaction 验证请求体 JSON 脱敏覆盖密码、密钥、令牌、API Key 与 Authorization 字段。
func TestBodyRedaction(t *testing.T) {
	raw := []byte(`{"user_id":"admin","password":"p1","pwd2":"p2","jwtSecret":"s3","access_token":"t4","apiKey":"k5","api_key":"k6","private_key":"pk7","credential":"c8","authorization":"Bearer abc","remark":"ok"}`)
	got := Body(raw)
	for _, leaked := range []string{"p1", "p2", "s3", "t4", "k5", "k6", "pk7", "c8", "Bearer abc"} {
		if strings.Contains(got, leaked) {
			t.Errorf("敏感字段值 %q 未被脱敏: %s", leaked, got)
		}
	}
	if !strings.Contains(got, `"user_id":"admin"`) || !strings.Contains(got, `"remark":"ok"`) {
		t.Errorf("非敏感字段被误修改: %s", got)
	}
}

// TestQueryRedaction 验证 URL Query 敏感参数脱敏同时保留普通查询参数。
func TestQueryRedaction(t *testing.T) {
	got := Query("page=1&token=eyJhbGciOiJIUzI1NiJ9&api_key=secret123&name=alice")
	if strings.Contains(got, "eyJhbGciOiJIUzI1NiJ9") || strings.Contains(got, "secret123") {
		t.Fatalf("Query 中的敏感值未被脱敏: %s", got)
	}
	if !strings.Contains(got, "page=1") || !strings.Contains(got, "name=alice") {
		t.Fatalf("Query 中的普通参数丢失: %s", got)
	}
	if Query("") != "" {
		t.Fatal("空 Query 应返回空串")
	}
}
