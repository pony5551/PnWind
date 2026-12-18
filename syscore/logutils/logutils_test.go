package logutils

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pntask"

	"github.com/jackc/pgx/v5/pgxpool"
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

// TestBodyRedactionFiveBypassVectors 验证 REQ-06 验收条件：
// 100% 封堵 5 类实证脱敏绕过（self_held_key、驼峰 privateKey、totp/totp_code 及数值型、
// application/x-www-form-urlencoded 表单、JSON Unicode 转义键名），且不误伤普通字段与超 64KB 截断文本。
func TestBodyRedactionFiveBypassVectors(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		mustHide []string
		mustKeep []string
	}{
		{
			name:     "self_held_key_json",
			input:    `{"act":"secret","self_held_key":"MY_REAL_TURN_MASTER_KEY_999","master_key":"MK_123","accessKey":"AK_456","enc_key":"EK_789"}`,
			mustHide: []string{"MY_REAL_TURN_MASTER_KEY_999", "MK_123", "AK_456", "EK_789"},
			mustKeep: []string{`"act":"secret"`},
		},
		{
			name:     "camelcase_privateKey_json",
			input:    `{"privateKey":"EC_PRIV_KEY_PLAIN_123","secretKey":"SK_999","sessionId":"SID_888","cookie":"td=abc"}`,
			mustHide: []string{"EC_PRIV_KEY_PLAIN_123", "SK_999", "SID_888", "td=abc"},
			mustKeep: []string{`"privateKey":"***"`},
		},
		{
			name:     "totp_and_otp_string_and_number",
			input:    `{"totp":"654321","totp_code":"987654","otp":112233,"otpCode":"445566","mnemonic":"word1 word2","seed_phrase":"seed_xyz","hotpot":"tasty"}`,
			mustHide: []string{"654321", "987654", "112233", "445566", "word1 word2", "seed_xyz"},
			mustKeep: []string{`"hotpot":"tasty"`},
		},
		{
			name:     "form_urlencoded_and_pct_encoded_key",
			input:    `username=admin&password=SuperSecretPass123&%70assword=PctEncodedPwd789&totp=654321&key=normal_key&page_key=p1`,
			mustHide: []string{"SuperSecretPass123", "PctEncodedPwd789", "654321"},
			mustKeep: []string{"username=admin", "key=normal_key", "page_key=p1"},
		},
		{
			name:     "json_unicode_escaped_key",
			input:    `{"\u0070assword":"UnicodeBypassPwd456","nested":[{"\u0073ecret_key":"NestedSecret777"}],"keyword":"search_term","page_key":"k1"}`,
			mustHide: []string{"UnicodeBypassPwd456", "NestedSecret777"},
			mustKeep: []string{`"keyword":"search_term"`, `"page_key":"k1"`},
		},
		{
			name:     "non_sensitive_keys_untouched",
			input:    `{"key":"v1","keyword":"v2","page_key":"v3","user_id":"u1","remark":"hello=world"}`,
			mustHide: nil,
			mustKeep: []string{`"key":"v1"`, `"keyword":"v2"`, `"page_key":"v3"`, `"user_id":"u1"`, `"remark":"hello=world"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Body([]byte(tc.input))
			for _, secret := range tc.mustHide {
				if strings.Contains(got, secret) {
					t.Errorf("敏感值 %q 泄露未脱敏: %s", secret, got)
				}
			}
			for _, keep := range tc.mustKeep {
				if !strings.Contains(got, keep) {
					t.Errorf("非敏感片段 %q 被误修改: %s", keep, got)
				}
			}
		})
	}

	// 超 64KB 截断 JSON：仍须 100% 脱敏（含 Unicode 键名、self_held_key、privateKey、数值 totp 及末尾被截断值），不误伤非敏感字段
	bigPad := strings.Repeat("a", maxBody)
	truncJSON := fmt.Sprintf(
		`{"page_key":"safe_page","self_held_key":"TRUNC_TURN_KEY","privateKey":"TRUNC_PRIV_KEY","\u0070assword":"TRUNC_UNI_PWD","totp":776655,"pad":"%s"}`,
		bigPad,
	)
	gotTrunc := Body([]byte(truncJSON))
	for _, leaked := range []string{"TRUNC_TURN_KEY", "TRUNC_PRIV_KEY", "TRUNC_UNI_PWD", "776655"} {
		if strings.Contains(gotTrunc, leaked) {
			t.Errorf("超 64KB 截断 JSON 中敏感值 %q 未被脱敏", leaked)
		}
	}
	if !strings.Contains(gotTrunc, `"page_key":"safe_page"`) {
		t.Error("超 64KB 截断 JSON 中非敏感字段 page_key 被误修改")
	}
	if !strings.Contains(gotTrunc, "只记了前") {
		t.Error("超 64KB 请求体缺少截断提示后缀")
	}

	// 超 64KB 截断表单
	truncForm := "user=alice&password=TRUNC_FORM_PASS&pad=" + bigPad
	gotTruncForm := Body([]byte(truncForm))
	if strings.Contains(gotTruncForm, "TRUNC_FORM_PASS") {
		t.Error("超 64KB 截断表单中密码未被脱敏")
	}
	if !strings.Contains(gotTruncForm, "user=alice") || !strings.Contains(gotTruncForm, "只记了前") {
		t.Error("超 64KB 截断表单结果异常")
	}
}

// TestQueryRedaction 验证 URL Query 敏感参数脱敏同时保留普通查询参数。
func TestQueryRedaction(t *testing.T) {
	got := Query("page=1&token=eyJhbGciOiJIUzI1NiJ9&api_key=secret123&privateKey=pk999&totp=123456&name=alice&key=ok")
	for _, leaked := range []string{"eyJhbGciOiJIUzI1NiJ9", "secret123", "pk999", "123456"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("Query 中的敏感值 %q 未被脱敏: %s", leaked, got)
		}
	}
	for _, keep := range []string{"page=1", "name=alice", "key=ok"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("Query 中的普通参数 %q 丢失: %s", keep, got)
		}
	}
	if Query("") != "" {
		t.Fatal("空 Query 应返回空串")
	}
}

// TestAsyncLogWriterBatchAndGracefulDrain 验证有界异步批量日志写入器在并发投递下的批量合并、
// 优雅停机全量排空以及有界满队非阻塞降级保护。
func TestAsyncLogWriterBatchAndGracefulDrain(t *testing.T) {
	savedFn := batchInsertFn
	defer func() { batchInsertFn = savedFn }()

	var totalInserted atomic.Int64
	var batchCalls atomic.Int64
	batchInsertFn = func(_ database.DB, items []SysOptLogItem) error {
		batchCalls.Add(1)
		totalInserted.Add(int64(len(items)))
		return nil
	}

	tasks := pntask.NewManager()
	if err := StartAsyncWriter(tasks); err != nil {
		t.Fatalf("启动异步日志写入器失败: %v", err)
	}

	dummyDB := &pgxpool.Pool{}
	const totalItems = 150
	var wg sync.WaitGroup
	for i := range totalItems {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			EnqueueLogOpt(dummyDB, &SysOptLogItem{
				UserType: 1,
				UserId:   "admin",
				Type:     "用户操作",
				Events:   "list",
				Details:  fmt.Sprintf("item-%d", idx),
			})
		}(i)
	}
	wg.Wait()

	// 立即优雅停机：必须排空通道内全部 150 条缓冲日志后返回
	tasks.Stop()

	if got := totalInserted.Load(); got != totalItems {
		t.Fatalf("优雅停机排空后应落库 %d 条，实际 %d 条", totalItems, got)
	}
	if calls := batchCalls.Load(); calls == 0 || calls >= totalItems {
		t.Fatalf("期望多条合并批量写入，实际批量调用次数=%d（总条数=%d）", calls, totalItems)
	}

	// 验证队列满时非阻塞降级丢弃，绝不阻塞调用方
	blockCh := make(chan struct{})
	firstEntered := make(chan struct{}, 1)
	batchInsertFn = func(_ database.DB, _ []SysOptLogItem) error {
		select {
		case firstEntered <- struct{}{}:
		default:
		}
		<-blockCh
		return nil
	}

	tasks2 := pntask.NewManager()
	if err := StartAsyncWriter(tasks2); err != nil {
		t.Fatalf("二次启动异步日志写入器失败: %v", err)
	}
	defaultAsyncWriter.dropped.Store(0)
	// 先触发一批进入阻塞的 batchInsertFn，再灌满 4096 槽位 + 额外 50 条验证不阻塞且计数丢弃
	for range asyncLogBatchSize {
		EnqueueLogOpt(dummyDB, &SysOptLogItem{UserId: "u", Events: "e"})
	}
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		close(blockCh)
		tasks2.Stop()
		t.Fatal("等待消费协程进入批写超时")
	}

	doneFlood := make(chan struct{})
	go func() {
		defer close(doneFlood)
		for range asyncLogBufSize + 200 {
			EnqueueLogOpt(dummyDB, &SysOptLogItem{UserId: "u", Events: "e"})
		}
	}()
	select {
	case <-doneFlood:
	case <-time.After(2 * time.Second):
		close(blockCh)
		tasks2.Stop()
		t.Fatal("有界队列满时 EnqueueLogOpt 发生阻塞")
	}
	if defaultAsyncWriter.dropped.Load() == 0 {
		t.Error("超过有界容量时应当记录降级丢弃计数")
	}
	close(blockCh)
	tasks2.Stop()
}

// TestAsyncLogFlushReadYourOwnWrites 验证 Flush 可在 200ms 定时窗口前将刚入队的日志立即刷盘，
// 保障操作日志列表与个人中心安全日志的 Read-Your-Own-Writes 一致性。
func TestAsyncLogFlushReadYourOwnWrites(t *testing.T) {
	origFn := batchInsertFn
	t.Cleanup(func() { batchInsertFn = origFn })

	var written atomic.Int64
	batchInsertFn = func(_ database.DB, items []SysOptLogItem) error {
		written.Add(int64(len(items)))
		return nil
	}

	tasks := pntask.NewManager()
	if err := StartAsyncWriter(tasks); err != nil {
		t.Fatalf("启动异步日志写入器失败: %v", err)
	}
	defer tasks.Stop()

	dummyDB := &pgxpool.Pool{}
	EnqueueLogOpt(dummyDB, &SysOptLogItem{UserId: "u1", Events: "list"})
	EnqueueLogOpt(dummyDB, &SysOptLogItem{UserId: "u1", Events: "edit"})

	Flush(context.Background())
	if got := written.Load(); got != 2 {
		t.Fatalf("Flush 返回后应立即落库 2 条，实际 %d 条", got)
	}
}

// TestRedactTruncatedJSONSinglePass 验证单遍扫描回退脱敏正确覆盖 Unicode 键转义、截断边界与非敏感零改动。
func TestRedactTruncatedJSONSinglePass(t *testing.T) {
	pad := strings.Repeat("a", maxBody+256)
	raw := []byte(`{"\u0070assword":"TRUNC_SECRET_001","totp":123456,"user":"alice","pad":"` + pad + `"}`)
	out := Body(raw)
	if strings.Contains(out, "TRUNC_SECRET_001") || strings.Contains(out, "123456") {
		t.Fatalf("超 64KB 截断 JSON 敏感字段未脱敏: %s", out[:min(200, len(out))])
	}
	if !strings.Contains(out, `"alice"`) || !strings.Contains(out, `"***"`) {
		t.Fatalf("普通字段应保留且敏感值应替换为 ***: %s", out[:min(200, len(out))])
	}

	plain := `{"name":"bob","count":42`
	if got := redactTruncatedJSON(plain); got != plain {
		t.Fatalf("无敏感键时应原样返回，期望 %q，实际 %q", plain, got)
	}
}
