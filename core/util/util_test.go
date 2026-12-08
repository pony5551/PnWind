package util

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestUnGZipBytesSafety(t *testing.T) {
	// 1. 合法 gzip 往返
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	const want = "hello PnWind gzip safety test"
	if _, err := zw.Write([]byte(want)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := UnGZipBytes(buf.Bytes())
	if err != nil {
		t.Fatalf("合法 gzip 解压失败: %v", err)
	}
	if string(got) != want {
		t.Fatalf("解压结果不匹配: got %q, want %q", string(got), want)
	}

	// 2. 非法数据必须返回 error，不可发生 nil 指针 panic
	if _, err := UnGZipBytes([]byte("not-a-gzip-stream")); err == nil {
		t.Fatal("非法 gzip 数据应当返回错误")
	}

	// 3. 超过上限的高压缩比 gzip 炸弹必须被拦截拒绝（防 OOM）
	var bombBuf bytes.Buffer
	bw, err := gzip.NewWriterLevel(&bombBuf, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	zeroChunk := make([]byte, 1<<20) // 1MB 全零块，压缩后仅数 KB
	for range 34 {                   // 34MB > 32MB 上限
		if _, err := bw.Write(zeroChunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := bw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := UnGZipBytes(bombBuf.Bytes()); err == nil || !strings.Contains(err.Error(), "超过大小限制") {
		t.Fatalf("超限 gzip 炸弹应当被拦截返回限制错误，实际 err=%v", err)
	}
}

func TestParseParamSquareBracketsBoundary(t *testing.T) {
	cases := []string{"", "[", "a[", "a[b", "a[b][c]", "a[]"}
	for _, tc := range cases {
		// 重点验证所有边界输入不触发越界 panic
		_, _ = ParseParamSquareBrackets(tc)
	}
	got, err := ParseParamSquareBrackets("user[profile][name]")
	if err != nil {
		t.Fatalf("正常解析失败: %v", err)
	}
	if got != "user.profile.name" {
		t.Fatalf("正常解析结果不符: got %q, want %q", got, "user.profile.name")
	}
}

func TestUnsafeString(t *testing.T) {
	if s := UnsafeString(nil); s != "" {
		t.Fatalf("nil 切片应返回空串，实际 %q", s)
	}
	if s := UnsafeString([]byte("abc")); s != "abc" {
		t.Fatalf("期望 abc，实际 %q", s)
	}
}

func TestStructToMapAndMapToStructNilSafety(t *testing.T) {
	if m := StructToMap(nil, "json"); len(m) != 0 {
		t.Fatalf("StructToMap(nil) 应返回空 map，实际 %v", m)
	}
	if m := StructToMap(123, "json"); len(m) != 0 {
		t.Fatalf("StructToMap(int) 应返回空 map，实际 %v", m)
	}

	type sample struct {
		Name   string `json:"name"`
		secret string // 非导出字段，不可 panic
	}
	s := sample{Name: "pn", secret: "hidden"}
	m := StructToMap(&s, "json")
	if m["name"] != "pn" {
		t.Fatalf("StructToMap 导出字段丢失: %v", m)
	}

	var dst sample
	if err := MapToStruct(map[string]any{"name": nil, "secret": "x"}, &dst); err != nil {
		t.Fatalf("MapToStruct 遇 nil 或非导出字段不应出错: %v", err)
	}
	if err := MapToStruct(map[string]any{"name": "ok"}, &dst); err != nil {
		t.Fatalf("MapToStruct 正常赋值失败: %v", err)
	}
	if dst.Name != "ok" {
		t.Fatalf("期望 dst.Name=ok，实际 %q", dst.Name)
	}
}
