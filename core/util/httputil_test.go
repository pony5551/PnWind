package util

import (
	"compress/gzip"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPnHttpConcurrentRespHeadIsolation 验证修复 fasthttp ResponseHeader 零拷贝逃逸后，
// 高并发出站 GET/POST 请求在返回后稍作等待（让 fasthttp 复用 Response 缓冲）仍不发生响应头串扰或竞态。
func TestPnHttpConcurrentRespHeadIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		w.Header().Set("X-Req-Id", id)
		if r.URL.Query().Get("gz") == "1" {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = zw.Write([]byte("body-" + id))
			_ = zw.Close()
			return
		}
		_, _ = w.Write([]byte("body-" + id))
	}))
	defer srv.Close()

	const workers = 16
	const rounds = 10
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for r := range rounds {
				id := fmt.Sprintf("w%d-r%d", wid, r)
				resp := &PnHttpRespData{}
				var err error
				if r%2 == 0 {
					err = PnHttpGet(srv.URL+"?id="+id+"&gz=1", map[string]string{"X-Client": id}, resp)
				} else {
					err = PnHttpPost(srv.URL+"?id="+id, "text/plain", map[string]string{"X-Client": id}, []byte("payload"), resp)
				}
				if err != nil {
					t.Errorf("请求 %s 失败: %v", id, err)
					return
				}
				// 主动让出片刻，使其他协程复用 fasthttp.Response；若 RespHead/RespBody 未深拷贝必串扰或触发 -race
				time.Sleep(time.Millisecond)
				if !strings.Contains(string(resp.RespHead), "X-Req-Id: "+id) {
					t.Errorf("响应头串扰或丢失! 期望含 %s，实际:\n%s", id, string(resp.RespHead))
				}
				if string(resp.RespBody) != "body-"+id {
					t.Errorf("响应体不匹配: got %q, want %q", string(resp.RespBody), "body-"+id)
				}
			}
		}(w)
	}
	wg.Wait()
}

func TestPnHttpNilRespData(t *testing.T) {
	if err := PnHttpGet("http://127.0.0.1:1", nil, nil); err == nil {
		t.Fatal("respData 为 nil 时应当返回错误")
	}
	if err := PnHttpPost("http://127.0.0.1:1", "text/plain", nil, nil, nil); err == nil {
		t.Fatal("respData 为 nil 时应当返回错误")
	}
}

// TestPnHttpSafeSSRFBlocked 验证显式安全客户端拦截非 http/https 协议以及环回、私网、云元数据、0.0.0.0/8 与 CGNAT 地址。
func TestPnHttpSafeSSRFBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret-internal"))
	}))
	defer srv.Close()

	blockedURLs := []string{
		srv.URL,
		"http://127.0.0.1:80/",
		"http://[::1]:80/",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://0.1.2.3/",
		"http://10.0.0.1/",
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_INFO",
	}
	for _, u := range blockedURLs {
		resp := &PnHttpRespData{}
		if err := PnHttpGetSafe(u, nil, resp); err == nil {
			t.Errorf("PnHttpGetSafe 应当拦截受限地址 %q，但却放行了", u)
		}
		if err := PnHttpPostSafe(u, "application/json", nil, []byte("{}"), resp); err == nil {
			t.Errorf("PnHttpPostSafe 应当拦截受限地址 %q，但却放行了", u)
		}
	}

	blockedIPs := []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "100.100.100.200", "0.0.0.0", "0.1.2.3", "::1", "::ffff:127.0.0.1", "fe80::1", "fc00::1"}
	for _, s := range blockedIPs {
		if !isBlockedSSRFIP(net.ParseIP(s)) {
			t.Errorf("IP %s 应当被 isBlockedSSRFIP 拦截", s)
		}
	}
	allowedIPs := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"}
	for _, s := range allowedIPs {
		if isBlockedSSRFIP(net.ParseIP(s)) {
			t.Errorf("公网 IP %s 不应被 isBlockedSSRFIP 误拦", s)
		}
	}
}
