// 文件职责：测试管理员个人中心自助修改密码接口（ProfileCont.Page_password / ProfileService.SetPassword）的
// 通道隔离、参数校验、外部账号拦截、防爆破限流、bcrypt/MD5 兼容性、事务 CAS 更新、受信浏览器清理及操作日志脱敏。
package sysauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// -------------------------------------------------------------------------
// 轻量隔离内存 pgx database.DB 桩（按用例独立实例，零全局状态，完整兼容 -race）
// -------------------------------------------------------------------------

type profileExecRecord struct {
	query string
	args  []any
}

type profileSQLState struct {
	mu                 sync.Mutex
	authSrc            string
	storedPassword     string
	accountNoRows      bool
	accountQueryErr    error
	updateRowsAffected int64
	trustedDeleteErr   error

	queryCount   int
	execs        []profileExecRecord
	txBegun      int
	txCommitted  int
	txRolledBack int
}

type profileMockDB struct {
	state *profileSQLState
}

func (db *profileMockDB) Begin(ctx context.Context) (pgx.Tx, error) {
	return db.BeginTx(ctx, pgx.TxOptions{})
}

func (db *profileMockDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	db.state.mu.Lock()
	db.state.txBegun++
	db.state.mu.Unlock()
	return &profileMockTx{db: db}, nil
}

func (db *profileMockDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (db *profileMockDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}

func (db *profileMockDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	db.state.mu.Lock()
	db.state.queryCount++
	noRows := db.state.accountNoRows
	qErr := db.state.accountQueryErr
	authSrc := db.state.authSrc
	pwd := db.state.storedPassword
	db.state.mu.Unlock()

	if qErr != nil {
		return nil, qErr
	}
	if strings.Contains(query, "FROM db_sys_logopt") {
		if strings.Contains(query, "COUNT(*)") {
			return &profileMockRows{cols: []string{"count"}, data: [][]any{{int64(1)}}, idx: -1}, nil
		}
		return &profileMockRows{
			cols: []string{"id", "type", "events", "details", "ip", "created_at"},
			data: [][]any{{int64(101), "认证安全", "login", "管理员登录[成功]", "127.0.0.1", time.Unix(1_800_000_000, 0)}},
			idx:  -1,
		}, nil
	}
	if strings.Contains(query, "FROM db_sys_admin") {
		if noRows {
			return &profileMockRows{cols: []string{"auth_src", "password"}, idx: -1}, nil
		}
		return &profileMockRows{
			cols: []string{"auth_src", "password"},
			data: [][]any{{authSrc, pwd}},
			idx:  -1,
		}, nil
	}
	return &profileMockRows{cols: []string{"v"}, idx: -1}, nil
}

func (db *profileMockDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return profileMockErrRow{err: err}
	}
	return &profileMockSingleRow{rows: rows}
}

func (db *profileMockDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	db.state.mu.Lock()
	db.state.execs = append(db.state.execs, profileExecRecord{
		query: query,
		args:  append([]any(nil), args...),
	})
	rowsAffected := db.state.updateRowsAffected
	delErr := db.state.trustedDeleteErr
	db.state.mu.Unlock()

	if strings.Contains(query, "DELETE FROM db_sys_trusted") {
		if delErr != nil {
			return pgconn.CommandTag{}, delErr
		}
		return pgconn.NewCommandTag("DELETE 1"), nil
	}
	if strings.Contains(query, "UPDATE db_sys_admin") {
		return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", rowsAffected)), nil
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

type profileMockTx struct{ db *profileMockDB }

func (t *profileMockTx) Begin(context.Context) (pgx.Tx, error)                  { return t, nil }
func (t *profileMockTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (t *profileMockTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (t *profileMockTx) Conn() *pgx.Conn                                        { return nil }
func (t *profileMockTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}
func (t *profileMockTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unused")
}
func (t *profileMockTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.db.Exec(ctx, sql, args...)
}
func (t *profileMockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.db.Query(ctx, sql, args...)
}
func (t *profileMockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.db.QueryRow(ctx, sql, args...)
}
func (t *profileMockTx) Commit(context.Context) error {
	t.db.state.mu.Lock()
	t.db.state.txCommitted++
	t.db.state.mu.Unlock()
	return nil
}
func (t *profileMockTx) Rollback(context.Context) error {
	t.db.state.mu.Lock()
	t.db.state.txRolledBack++
	t.db.state.mu.Unlock()
	return nil
}

type profileMockErrRow struct{ err error }

func (r profileMockErrRow) Scan(...any) error { return r.err }

type profileMockSingleRow struct{ rows pgx.Rows }

func (r *profileMockSingleRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type profileMockRows struct {
	cols []string
	data [][]any
	idx  int
}

func (r *profileMockRows) Close()                        {}
func (r *profileMockRows) Err() error                    { return nil }
func (r *profileMockRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *profileMockRows) Conn() *pgx.Conn               { return nil }
func (r *profileMockRows) TypeMap() *pgtype.Map          { return nil }
func (r *profileMockRows) RawValues() [][]byte           { return nil }
func (r *profileMockRows) FieldDescriptions() []pgconn.FieldDescription {
	fds := make([]pgconn.FieldDescription, len(r.cols))
	for i, c := range r.cols {
		fds[i] = pgconn.FieldDescription{Name: c}
	}
	return fds
}
func (r *profileMockRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}
func (r *profileMockRows) Scan(dest ...any) error {
	row := r.data[r.idx]
	for i, d := range dest {
		if i >= len(row) || row[i] == nil {
			continue
		}
		rv := reflect.ValueOf(d).Elem()
		vv := reflect.ValueOf(row[i])
		if vv.Type().AssignableTo(rv.Type()) {
			rv.Set(vv)
		} else if vv.Type().ConvertibleTo(rv.Type()) {
			rv.Set(vv.Convert(rv.Type()))
		}
	}
	return nil
}
func (r *profileMockRows) Values() ([]any, error) { return r.data[r.idx], nil }

func openProfileTestDB(t *testing.T, st *profileSQLState) (database.DB, *profileSQLState) {
	t.Helper()
	if st == nil {
		st = &profileSQLState{}
	}
	return &profileMockDB{state: st}, st
}

// callProfileAct 通过真实 Fiber 路由与 utils.ErrorHandler 调用 ProfileCont 的指定处理方法并解码统一响应体。
func callProfileAct(t *testing.T, db database.DB, tok pncontext.TokenInfo, fn func(*ProfileCont, *pncontext.PnContext) error, body string) pncontext.Resp {
	t.Helper()
	cont := &ProfileCont{}
	app := fiber.New(fiber.Config{ErrorHandler: utils.ErrorHandler})
	app.Post("/act", func(ctx fiber.Ctx) error {
		pnctx := &pncontext.PnContext{
			Ctx:       ctx,
			DB:        db,
			TokenList: tok,
		}
		return fn(cont, pnctx)
	})
	req, err := http.NewRequest(http.MethodPost, "/act", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("构造测试请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// -race 模式下单次 bcrypt(cost=12) 耗时可达 1~2 秒，双密码修改最多执行 3 次 bcrypt，显式放宽 Fiber 测试超时
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatalf("执行测试请求失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out pncontext.Resp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("解码响应体失败: %v", err)
	}
	return out
}

// callProfilePassword 通过真实 Fiber 路由与 utils.ErrorHandler 调用 ProfileCont.Page_password 并解码统一响应体。
func callProfilePassword(t *testing.T, db database.DB, tok pncontext.TokenInfo, body string) pncontext.Resp {
	return callProfileAct(t, db, tok, (*ProfileCont).Page_password, body)
}

func hasExecContaining(execs []profileExecRecord, substr string) bool {
	for _, rec := range execs {
		if strings.Contains(rec.query, substr) {
			return true
		}
	}
	return false
}

func findExecContaining(t *testing.T, execs []profileExecRecord, substr string) profileExecRecord {
	t.Helper()
	for _, rec := range execs {
		if strings.Contains(rec.query, substr) {
			return rec
		}
	}
	t.Fatalf("未找到包含 %q 的 SQL 执行记录，全部记录=%v", substr, execs)
	return profileExecRecord{}
}

const (
	testOldMD5   = "0123456789abcdef0123456789abcdef"
	testWrongMD5 = "ffffffffffffffffffffffffffffffff"
	testNewMD5   = "abcdef0123456789abcdef0123456789"
	testNew2MD5  = "11112222333344445555666677778888"
)

var (
	testOldBcryptOnce sync.Once
	testOldBcryptHash string
	testOldBcryptErr  error
)

// getTestOldBcrypt 惰性生成一次 testOldMD5 的真实 bcrypt 摘要供各用例复用，减少 -race 下重复生成耗时。
func getTestOldBcrypt(t *testing.T) string {
	t.Helper()
	testOldBcryptOnce.Do(func() {
		testOldBcryptHash, testOldBcryptErr = utils.HashPassword(testOldMD5)
	})
	if testOldBcryptErr != nil {
		t.Fatalf("生成测试 bcrypt 哈希失败: %v", testOldBcryptErr)
	}
	return testOldBcryptHash
}

// TestProfilePasswordAuthGuard 验证管理员通道纵深防御校验：
// 空令牌、普通用户令牌（UserTypeUser）以及空 user_id 管理员令牌均返回 -30002 且不触库。
func TestProfilePasswordAuthGuard(t *testing.T) {
	db, st := openProfileTestDB(t, &profileSQLState{updateRowsAffected: 1})
	payload := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

	cases := []struct {
		name string
		tok  pncontext.TokenInfo
	}{
		{name: "nil_token", tok: nil},
		{name: "user_token", tok: &sysmodels.SysTokenList{UserType: sysmodels.UserTypeUser, UserId: "user_1"}},
		{name: "admin_empty_uid", tok: &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callProfilePassword(t, db, tc.tok, payload)
			if res.Code != utils.Resp_code_authFail30002 {
				t.Fatalf("期望返回 %d，实际 code=%d msg=%q", utils.Resp_code_authFail30002, res.Code, res.Message)
			}
		})
	}
	if st.queryCount != 0 || len(st.execs) != 0 {
		t.Fatalf("非法令牌拦截前不应触库: queryCount=%d execs=%d", st.queryCount, len(st.execs))
	}
}

// TestProfilePasswordValidationNoGuardConsume 验证表单校验与业务基础校验：
// 缺失原密码、非 32 位十六进制新密码、新登录密码与新二次密码同时为空、新登录密码与原密码相同均返回 -20002，
// 且重复触发不消耗 AdminPwdTake 防爆破次数。
func TestProfilePasswordValidationNoGuardConsume(t *testing.T) {
	const uid = "test-admin-validation-uid"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     testOldMD5,
		updateRowsAffected: 1,
	})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}

	badCases := []struct {
		name    string
		body    string
		wantMsg string
	}{
		{
			name: "missing_old_password",
			body: `{"new_password":"` + testNewMD5 + `"}`,
		},
		{
			name: "invalid_new_password_len",
			body: `{"old_password":"` + testOldMD5 + `","new_password":"short"}`,
		},
		{
			name: "invalid_new_password_nonhex",
			body: `{"old_password":"` + testOldMD5 + `","new_password":"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}`,
		},
		{
			name: "invalid_new_password2_nonhex",
			body: `{"old_password":"` + testOldMD5 + `","new_password2":"gggggggggggggggggggggggggggggggg"}`,
		},
		{
			name:    "both_new_passwords_empty",
			body:    `{"old_password":"` + testOldMD5 + `"}`,
			wantMsg: "新登录密码、新二次密码至少填写一项",
		},
		{
			name:    "new_password_equals_old",
			body:    `{"old_password":"` + testOldMD5 + `","new_password":"` + testOldMD5 + `"}`,
			wantMsg: "新登录密码不能与原登录密码相同",
		},
	}

	// 反复提交非法请求（超过 5 次阈值），全部应返回 -20002 且既不触库也不消耗限流额度
	for range 2 {
		for _, tc := range badCases {
			res := callProfilePassword(t, db, tok, tc.body)
			if res.Code != utils.Resp_code_paramParsel20002 {
				t.Fatalf("[%s] 期望返回 %d，实际 code=%d msg=%q", tc.name, utils.Resp_code_paramParsel20002, res.Code, res.Message)
			}
			if tc.wantMsg != "" && res.Message != tc.wantMsg {
				t.Fatalf("[%s] 期望提示 %q，实际 %q", tc.name, tc.wantMsg, res.Message)
			}
		}
	}
	if st.queryCount != 0 {
		t.Fatalf("参数校验拦截前不应查询数据库，实际 queryCount=%d", st.queryCount)
	}

	// 验证限流额度完好：仍可正常发起 5 次错误原密码核验而不提前锁定
	wrongBody := `{"old_password":"` + testWrongMD5 + `","new_password":"` + testNewMD5 + `"}`
	for i := 1; i <= 5; i++ {
		res := callProfilePassword(t, db, tok, wrongBody)
		if res.Code != utils.Resp_code_OptFail90002 {
			t.Fatalf("参数校验不应消耗限流次数，第 %d 次错误密码期望 %d，实际 code=%d", i, utils.Resp_code_OptFail90002, res.Code)
		}
	}
}

// TestProfilePasswordExternalAccountBlocked 验证外部身份源（ldap / oidc）账号改密请求返回 -90002 且不消耗限流次数。
func TestProfilePasswordExternalAccountBlocked(t *testing.T) {
	const uid = "test-admin-external-uid"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}
	body := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

	for _, src := range []string{"ldap", "oidc"} {
		db, st := openProfileTestDB(t, &profileSQLState{
			authSrc:            src,
			storedPassword:     "",
			updateRowsAffected: 1,
		})
		for range 4 {
			res := callProfilePassword(t, db, tok, body)
			if res.Code != utils.Resp_code_OptFail90002 || res.Message != extPwdMsg {
				t.Fatalf("外部账号(%s) 期望 code=%d msg=%q，实际 code=%d msg=%q",
					src, utils.Resp_code_OptFail90002, extPwdMsg, res.Code, res.Message)
			}
		}
		if len(st.execs) != 0 {
			t.Fatalf("外部账号(%s) 不应执行写操作: %v", src, st.execs)
		}
	}

	// 累计被拒 8 次后，验证该 userId 未被计入本地改密限流表（5 次额度完好）
	for i := 1; i <= 5; i++ {
		if !authservice.AdminPwdTake(uid) {
			t.Fatalf("外部账号拦截不应消耗 AdminPwdTake，第 %d 次预占失败", i)
		}
	}
}

// TestProfilePasswordAccountNotFound 验证账号不存在或已逻辑删除时返回 -10002 且不消耗限流次数。
func TestProfilePasswordAccountNotFound(t *testing.T) {
	const uid = "test-admin-norows-uid"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	db, _ := openProfileTestDB(t, &profileSQLState{accountNoRows: true})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}
	body := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

	res := callProfilePassword(t, db, tok, body)
	if res.Code != utils.Resp_code_loginFail10002 {
		t.Fatalf("账号不存在期望返回 %d，实际 code=%d msg=%q", utils.Resp_code_loginFail10002, res.Code, res.Message)
	}
	for i := 1; i <= 5; i++ {
		if !authservice.AdminPwdTake(uid) {
			t.Fatalf("账号不存在不应消耗 AdminPwdTake，第 %d 次预占失败", i)
		}
	}
}

// TestProfilePasswordWrongOldPwdAndLockout 验证原密码错误返回 -90002、连错 5 次后第 6 次返回 -10041，
// 以及核验通过后通过 AdminPwdReset 清零失败计数。
func TestProfilePasswordWrongOldPwdAndLockout(t *testing.T) {
	storedHash := getTestOldBcrypt(t)

	// 1. 连错 5 次后第 6 次（即使提交正确原密码）必须返回 -10041 锁定
	const lockUID = "test-admin-lockout-uid"
	t.Cleanup(func() { authservice.AdminPwdReset(lockUID) })

	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     storedHash,
		updateRowsAffected: 1,
	})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: lockUID}
	wrongBody := `{"old_password":"` + testWrongMD5 + `","new_password":"` + testNewMD5 + `"}`
	goodBody := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

	for i := 1; i <= 5; i++ {
		res := callProfilePassword(t, db, tok, wrongBody)
		if res.Code != utils.Resp_code_OptFail90002 || res.Message != "原登录密码不正确" {
			t.Fatalf("第 %d 次错密期望 code=%d msg=原登录密码不正确，实际 code=%d msg=%q",
				i, utils.Resp_code_OptFail90002, res.Code, res.Message)
		}
	}
	lockedRes := callProfilePassword(t, db, tok, goodBody)
	if lockedRes.Code != utils.Resp_code_loginFail10041 {
		t.Fatalf("连错 5 次后第 6 次期望返回 %d 锁定，实际 code=%d msg=%q",
			utils.Resp_code_loginFail10041, lockedRes.Code, lockedRes.Message)
	}
	if len(st.execs) != 0 {
		t.Fatalf("错密与锁定期间不应执行写库 SQL: %v", st.execs)
	}

	// 2. 错 4 次后第 5 次输对：成功修改并清零失败计数，随后再错 5 次仍全部返回 -90002，第 6 次才锁
	const resetUID = "test-admin-reset-uid"
	t.Cleanup(func() { authservice.AdminPwdReset(resetUID) })
	db2, _ := openProfileTestDB(t, &profileSQLState{
		storedPassword:     storedHash,
		updateRowsAffected: 1,
	})
	tok2 := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: resetUID}
	for i := 1; i <= 4; i++ {
		res := callProfilePassword(t, db2, tok2, wrongBody)
		if res.Code != utils.Resp_code_OptFail90002 {
			t.Fatalf("第 %d 次错密期望 %d，实际 %d", i, utils.Resp_code_OptFail90002, res.Code)
		}
	}
	okRes := callProfilePassword(t, db2, tok2, goodBody)
	if okRes.Code != 0 {
		t.Fatalf("第 5 次提交正确原密码应当成功，实际 code=%d msg=%q", okRes.Code, okRes.Message)
	}
	for i := 1; i <= 5; i++ {
		res := callProfilePassword(t, db2, tok2, wrongBody)
		if res.Code != utils.Resp_code_OptFail90002 {
			t.Fatalf("成功清零后第 %d 次错密不应提前锁定，实际 code=%d", i, res.Code)
		}
	}
	if res := callProfilePassword(t, db2, tok2, wrongBody); res.Code != utils.Resp_code_loginFail10041 {
		t.Fatalf("清零后再错满 5 次，第 6 次应返回 %d，实际 %d", utils.Resp_code_loginFail10041, res.Code)
	}
}

// TestProfilePasswordLoginPwdOnly 验证仅修改登录密码的完整链路（覆盖 bcrypt 原密码与升级前 32 位 MD5 原密码）：
// 新密码经 bcrypt 落库、带 CAS 条件与 must_change_pwd 条件清零、事务内清空 db_sys_trusted、保留当前在线令牌。
func TestProfilePasswordLoginPwdOnly(t *testing.T) {
	storedBcrypt := getTestOldBcrypt(t)

	cases := []struct {
		name      string
		uid       string
		storedPwd string
	}{
		{name: "stored_bcrypt", uid: "test-admin-login-bcrypt", storedPwd: storedBcrypt},
		{name: "stored_legacy_md5", uid: "test-admin-login-md5", storedPwd: testOldMD5},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { authservice.AdminPwdReset(tc.uid) })

			db, st := openProfileTestDB(t, &profileSQLState{
				storedPassword:     tc.storedPwd,
				updateRowsAffected: 1,
			})
			tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: tc.uid}
			body := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

			res := callProfilePassword(t, db, tok, body)
			if res.Code != 0 || res.Message != "密码已修改" {
				t.Fatalf("仅改登录密码期望成功，实际 code=%d msg=%q", res.Code, res.Message)
			}
			if st.txBegun != 1 || st.txCommitted != 1 || st.txRolledBack != 0 {
				t.Fatalf("事务状态异常: begun=%d committed=%d rolledBack=%d", st.txBegun, st.txCommitted, st.txRolledBack)
			}

			upd := findExecContaining(t, st.execs, "UPDATE db_sys_admin")
			for _, wantClause := range []string{
				"COALESCE(NULLIF($1, ''), password)",
				"COALESCE(NULLIF($2, ''), password2)",
				"must_change_pwd = CASE WHEN $1 <> '' THEN false ELSE must_change_pwd END",
				"auth_src = ''",
				"password = $4",
				"deleted_at IS NULL",
			} {
				if !strings.Contains(upd.query, wantClause) {
					t.Fatalf("UPDATE db_sys_admin 缺少关键子句 %q: %s", wantClause, upd.query)
				}
			}
			if len(upd.args) != 4 {
				t.Fatalf("期望 4 个 SQL 绑定参数，实际 %d", len(upd.args))
			}
			s1, ok1 := upd.args[0].(string)
			if !ok1 || !utils.IsBcryptHash(s1) {
				t.Fatalf("$1 应为 bcrypt 摘要，实际 %#v", upd.args[0])
			}
			if verified, _ := utils.VerifyPassword(s1, testNewMD5); !verified {
				t.Fatal("$1 bcrypt 摘要与提交的新登录密码不匹配")
			}
			if s2, ok2 := upd.args[1].(string); !ok2 || s2 != "" {
				t.Fatalf("仅改登录密码时 $2 应为空串，实际 %#v", upd.args[1])
			}
			if s3, ok3 := upd.args[2].(string); !ok3 || s3 != tc.uid {
				t.Fatalf("$3 user_id 不匹配: %#v", upd.args[2])
			}
			if s4, ok4 := upd.args[3].(string); !ok4 || s4 != tc.storedPwd {
				t.Fatalf("$4 CAS 原密码摘要不匹配: %#v", upd.args[3])
			}

			del := findExecContaining(t, st.execs, "DELETE FROM db_sys_trusted")
			if len(del.args) != 1 || del.args[0] != tc.uid {
				t.Fatalf("清理受信浏览器参数不匹配: %#v", del.args)
			}
			if hasExecContaining(st.execs, "db_sys_tokenlist") {
				t.Fatalf("自助修改密码不应删除当前在线会话 db_sys_tokenlist: %v", st.execs)
			}
		})
	}
}

// TestProfilePasswordSecondaryPwdOnly 验证仅修改二次密码时：
// $1 传空串（SQL CASE 保持 must_change_pwd 原值）、$2 为 bcrypt 摘要、不清理 db_sys_trusted、保留在线会话。
func TestProfilePasswordSecondaryPwdOnly(t *testing.T) {
	const uid = "test-admin-pwd2-only"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	storedBcrypt := getTestOldBcrypt(t)
	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     storedBcrypt,
		updateRowsAffected: 1,
	})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}
	body := `{"old_password":"` + testOldMD5 + `","new_password2":"` + testNew2MD5 + `"}`

	res := callProfilePassword(t, db, tok, body)
	if res.Code != 0 || res.Message != "密码已修改" {
		t.Fatalf("仅改二次密码期望成功，实际 code=%d msg=%q", res.Code, res.Message)
	}
	upd := findExecContaining(t, st.execs, "UPDATE db_sys_admin")
	if len(upd.args) != 4 {
		t.Fatalf("期望 4 个 SQL 绑定参数，实际 %d", len(upd.args))
	}
	if s1, ok1 := upd.args[0].(string); !ok1 || s1 != "" {
		t.Fatalf("仅改二次密码时 $1 应为空串以保留 must_change_pwd，实际 %#v", upd.args[0])
	}
	s2, ok2 := upd.args[1].(string)
	if !ok2 || !utils.IsBcryptHash(s2) {
		t.Fatalf("仅改二次密码时 $2 应为 bcrypt 摘要，实际 %#v", upd.args[1])
	}
	if verified, _ := utils.VerifyPassword(s2, testNew2MD5); !verified {
		t.Fatal("$2 bcrypt 摘要与提交的新二次密码不匹配")
	}
	if hasExecContaining(st.execs, "DELETE FROM db_sys_trusted") {
		t.Fatalf("仅改二次密码不应清空 db_sys_trusted: %v", st.execs)
	}
	if hasExecContaining(st.execs, "db_sys_tokenlist") {
		t.Fatalf("仅改二次密码不应删除当前在线会话: %v", st.execs)
	}
}

// TestProfilePasswordBothPasswords 验证同时修改登录密码与二次密码：
// 双密码均经 bcrypt 落库、触发 must_change_pwd=false、清空 db_sys_trusted 且保留当前会话。
func TestProfilePasswordBothPasswords(t *testing.T) {
	const uid = "test-admin-both-pwds"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	storedBcrypt := getTestOldBcrypt(t)
	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     storedBcrypt,
		updateRowsAffected: 1,
	})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}
	body := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `","new_password2":"` + testNew2MD5 + `"}`

	res := callProfilePassword(t, db, tok, body)
	if res.Code != 0 || res.Message != "密码已修改" {
		t.Fatalf("同时修改双密码期望成功，实际 code=%d msg=%q", res.Code, res.Message)
	}
	upd := findExecContaining(t, st.execs, "UPDATE db_sys_admin")
	s1, _ := upd.args[0].(string)
	s2, _ := upd.args[1].(string)
	if !utils.IsBcryptHash(s1) || !utils.IsBcryptHash(s2) {
		t.Fatalf("双密码均应以 bcrypt 落库: $1=%q $2=%q", s1, s2)
	}
	if ok, _ := utils.VerifyPassword(s1, testNewMD5); !ok {
		t.Fatal("$1 与新登录密码不匹配")
	}
	if ok, _ := utils.VerifyPassword(s2, testNew2MD5); !ok {
		t.Fatal("$2 与新二次密码不匹配")
	}
	if !hasExecContaining(st.execs, "DELETE FROM db_sys_trusted") {
		t.Fatalf("同时修改双密码时应在事务内清空 db_sys_trusted: %v", st.execs)
	}
	if hasExecContaining(st.execs, "db_sys_tokenlist") {
		t.Fatalf("同时修改双密码不应删除当前在线会话: %v", st.execs)
	}
}

// TestProfilePasswordCASMiss 验证 CAS 条件未命中（RowsAffected=0，核验期间密码在别处已被重置/修改）：
// 返回 -90002 且绝不误删 db_sys_trusted。
func TestProfilePasswordCASMiss(t *testing.T) {
	const uid = "test-admin-cas-miss"
	t.Cleanup(func() { authservice.AdminPwdReset(uid) })

	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     testOldMD5,
		updateRowsAffected: 0,
	})
	tok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid}
	body := `{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `"}`

	res := callProfilePassword(t, db, tok, body)
	if res.Code != utils.Resp_code_OptFail90002 || res.Message != "密码刚刚在别处被修改，请刷新后重试" {
		t.Fatalf("CAS 未命中期望 code=%d 冲突提示，实际 code=%d msg=%q", utils.Resp_code_OptFail90002, res.Code, res.Message)
	}
	if hasExecContaining(st.execs, "DELETE FROM db_sys_trusted") {
		t.Fatalf("CAS 未命中时绝不应误删 db_sys_trusted: %v", st.execs)
	}
}

// TestProfilePasswordTrustedDeleteRollback 验证事务内清理 db_sys_trusted 失败时事务完整回滚且 SetPassword 返回 false 与错误。
func TestProfilePasswordTrustedDeleteRollback(t *testing.T) {
	const uid = "test-admin-tx-rollback"
	db, st := openProfileTestDB(t, &profileSQLState{
		storedPassword:     testOldMD5,
		updateRowsAffected: 1,
		trustedDeleteErr:   errors.New("simulated trusted delete error"),
	})
	pnctx := &pncontext.PnContext{
		DB:        db,
		TokenList: &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: uid},
	}
	svc := &ProfileService{}
	ok, err := svc.SetPassword(pnctx, testOldMD5, "$2a$12$dummyhash", "")
	if err == nil || ok {
		t.Fatalf("DELETE FROM db_sys_trusted 失败时应返回 false 与错误，实际 ok=%v err=%v", ok, err)
	}
	if st.txBegun != 1 || st.txRolledBack != 1 || st.txCommitted != 0 {
		t.Fatalf("期望事务回滚: begun=%d rolledBack=%d committed=%d", st.txBegun, st.txRolledBack, st.txCommitted)
	}
}

// TestProfilePasswordLogRedaction 验证操作日志脱敏函数 logutils.Body 对
// old_password / new_password / new_password2 全部脱敏为 ***（覆盖 JSON 与表单格式）。
func TestProfilePasswordLogRedaction(t *testing.T) {
	jsonBody := []byte(`{"old_password":"` + testOldMD5 + `","new_password":"` + testNewMD5 + `","new_password2":"` + testNew2MD5 + `"}`)
	redactedJSON := logutils.Body(jsonBody)
	for _, secret := range []string{testOldMD5, testNewMD5, testNew2MD5} {
		if strings.Contains(redactedJSON, secret) {
			t.Fatalf("JSON 脱敏后仍泄露口令摘要 %q: %s", secret, redactedJSON)
		}
	}
	for _, key := range []string{`"old_password":"***"`, `"new_password":"***"`, `"new_password2":"***"`} {
		if !strings.Contains(redactedJSON, key) {
			t.Fatalf("JSON 脱敏结果缺少预期字段 %s: %s", key, redactedJSON)
		}
	}

	formBody := []byte("old_password=" + testOldMD5 + "&new_password=" + testNewMD5 + "&new_password2=" + testNew2MD5)
	redactedForm := logutils.Body(formBody)
	for _, secret := range []string{testOldMD5, testNewMD5, testNew2MD5} {
		if strings.Contains(redactedForm, secret) {
			t.Fatalf("表单脱敏后仍泄露口令摘要 %q: %s", secret, redactedForm)
		}
	}
	if redactedForm != "old_password=***&new_password=***&new_password2=***" {
		t.Fatalf("表单脱敏结果异常: %s", redactedForm)
	}
}

// TestProfileEditAvatarAndLogs 验证管理员账户设置新增接口（edit / setavatar / logs）：
// 通道隔离（拦截普通用户令牌）、SVG XSS 头像拦截、正常修改昵称与简介、正常更新头像与查询本人日志。
func TestProfileEditAvatarAndLogs(t *testing.T) {
	db, st := openProfileTestDB(t, &profileSQLState{updateRowsAffected: 1})
	userTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeUser, UserId: "u_user"}
	adminTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: "u_admin"}

	// 1. 普通用户令牌调用管理员接口一律返回 -30002
	if res := callProfileAct(t, db, userTok, (*ProfileCont).Page_edit, `{"real_name":"昵称","remark":"简介"}`); res.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("用户令牌调用管理员 edit 应返回 -30002，实际 %d", res.Code)
	}
	if res := callProfileAct(t, db, userTok, (*ProfileCont).Page_setavatar, `{"avatar":"data:image/png;base64,iVBORw0KGgo="}`); res.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("用户令牌调用管理员 setavatar 应返回 -30002，实际 %d", res.Code)
	}
	if res := callProfileAct(t, db, userTok, (*ProfileCont).Page_logs, `{}`); res.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("用户令牌调用管理员 logs 应返回 -30002，实际 %d", res.Code)
	}

	// 2. 管理员修改昵称与简介（仅更新 real_name 与 remark，不含 email/phone）
	resEdit := callProfileAct(t, db, adminTok, (*ProfileCont).Page_edit, `{"real_name":" 运维主管 ","remark":"负责华东机房"}`)
	if resEdit.Code != 0 {
		t.Fatalf("管理员 edit 期望成功，实际 code=%d msg=%q", resEdit.Code, resEdit.Message)
	}
	updEdit := findExecContaining(t, st.execs, "SET real_name=$1, remark=$2")
	if len(updEdit.args) != 3 || updEdit.args[0] != "运维主管" || updEdit.args[1] != "负责华东机房" || updEdit.args[2] != "u_admin" {
		t.Fatalf("管理员 edit SQL 参数异常: %#v", updEdit.args)
	}

	// 3. 管理员更新头像：拦截 SVG XSS，放行合法 PNG base64
	badAvatar := callProfileAct(t, db, adminTok, (*ProfileCont).Page_setavatar, `{"avatar":"data:image/svg+xml;base64,PHN2Zy8+"}`)
	if badAvatar.Code != utils.Resp_code_paramParsel20002 {
		t.Fatalf("SVG 头像应当被拦截返回 -20002，实际 code=%d", badAvatar.Code)
	}
	okAvatar := callProfileAct(t, db, adminTok, (*ProfileCont).Page_setavatar, `{"avatar":"data:image/png;base64,iVBORw0KGgo="}`)
	if okAvatar.Code != 0 {
		t.Fatalf("合法 PNG 头像更新期望成功，实际 code=%d msg=%q", okAvatar.Code, okAvatar.Message)
	}
	updAvatar := findExecContaining(t, st.execs, "SET avatar=$1")
	if len(updAvatar.args) != 2 || updAvatar.args[1] != "u_admin" {
		t.Fatalf("管理员 setavatar SQL 参数异常: %#v", updAvatar.args)
	}

	// 4. 管理员分页查询本人安全日志
	resLogs := callProfileAct(t, db, adminTok, (*ProfileCont).Page_logs, `{"currentPage":1,"pageSize":10}`)
	if resLogs.Code != 0 {
		t.Fatalf("管理员 logs 期望成功，实际 code=%d msg=%q", resLogs.Code, resLogs.Message)
	}
}
