// 文件职责：测试普通用户个人中心控制器（MyProfileCont.Page_edit / Page_setavatar / Page_logs）的
// 用户通道隔离（拒绝管理员与空令牌）、头像白名单防 XSS、本人资料修改及安全日志按 user_type=2 隔离查询。
package sysuser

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
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type myProfileExecRecord struct {
	query string
	args  []any
}

type myProfileQueryRecord struct {
	query string
	args  []any
}

type myProfileSQLState struct {
	mu                 sync.Mutex
	storedLoginPwd     string
	updateRowsAffected int64
	execs              []myProfileExecRecord
	queries            []myProfileQueryRecord
}

type myProfileMockDB struct{ state *myProfileSQLState }

func (db *myProfileMockDB) Begin(context.Context) (pgx.Tx, error) { return nil, errors.New("unused") }
func (db *myProfileMockDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	return nil, errors.New("unused")
}
func (db *myProfileMockDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (db *myProfileMockDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}

func (db *myProfileMockDB) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	db.state.mu.Lock()
	db.state.queries = append(db.state.queries, myProfileQueryRecord{
		query: query,
		args:  append([]any(nil), args...),
	})
	lp := db.state.storedLoginPwd
	db.state.mu.Unlock()

	if strings.Contains(query, "select password from db_sys_users") {
		return &myProfileRows{
			cols: []string{"password"},
			data: [][]any{{lp}},
			idx:  -1,
		}, nil
	}
	if strings.Contains(query, "FROM db_sys_logopt") {
		if strings.Contains(query, "COUNT(*)") {
			return &myProfileRows{cols: []string{"count"}, data: [][]any{{int64(1)}}, idx: -1}, nil
		}
		return &myProfileRows{
			cols: []string{"id", "type", "events", "details", "ip", "created_at"},
			data: [][]any{{int64(202), "认证安全", "login", "用户登录[成功]", "127.0.0.1", time.Unix(1_800_000_000, 0)}},
			idx:  -1,
		}, nil
	}
	return &myProfileRows{cols: []string{"v"}, idx: -1}, nil
}

func (db *myProfileMockDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return myProfileErrRow{err: err}
	}
	return &myProfileSingleRow{rows: rows}
}

func (db *myProfileMockDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	db.state.mu.Lock()
	db.state.execs = append(db.state.execs, myProfileExecRecord{
		query: query,
		args:  append([]any(nil), args...),
	})
	affected := db.state.updateRowsAffected
	db.state.mu.Unlock()
	return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", affected)), nil
}

type myProfileErrRow struct{ err error }

func (r myProfileErrRow) Scan(...any) error { return r.err }

type myProfileSingleRow struct{ rows pgx.Rows }

func (r *myProfileSingleRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type myProfileRows struct {
	cols []string
	data [][]any
	idx  int
}

func (r *myProfileRows) Close()                        {}
func (r *myProfileRows) Err() error                    { return nil }
func (r *myProfileRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *myProfileRows) Conn() *pgx.Conn               { return nil }
func (r *myProfileRows) TypeMap() *pgtype.Map          { return nil }
func (r *myProfileRows) RawValues() [][]byte           { return nil }
func (r *myProfileRows) FieldDescriptions() []pgconn.FieldDescription {
	fds := make([]pgconn.FieldDescription, len(r.cols))
	for i, c := range r.cols {
		fds[i] = pgconn.FieldDescription{Name: c}
	}
	return fds
}
func (r *myProfileRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}
func (r *myProfileRows) Scan(dest ...any) error {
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
func (r *myProfileRows) Values() ([]any, error) { return r.data[r.idx], nil }

func callMyProfileAct(t *testing.T, db database.DB, tok pncontext.TokenInfo, fn func(*MyProfileCont, *pncontext.PnContext) error, body string) pncontext.Resp {
	t.Helper()
	cont := &MyProfileCont{}
	app := fiber.New(fiber.Config{ErrorHandler: utils.ErrorHandler})
	app.Post("/act", func(ctx fiber.Ctx) error {
		return fn(cont, &pncontext.PnContext{
			Ctx:       ctx,
			DB:        db,
			TokenList: tok,
		})
	})
	req, err := http.NewRequest(http.MethodPost, "/act", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("构造测试请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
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

// TestMyProfileEditAvatarAndLogs 验证普通用户账户设置接口：
// 拒绝管理员令牌与空令牌、拒绝 SVG XSS 头像、仅更新 db_sys_users 的 name/remark/avatar、日志严格限定 user_type=2。
func TestMyProfileEditAvatarAndLogs(t *testing.T) {
	st := &myProfileSQLState{updateRowsAffected: 1}
	db := &myProfileMockDB{state: st}

	adminTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: "superadmin"}
	userTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeUser, UserId: "10001"}

	// 1. 管理员令牌或空令牌调用普通用户接口一律返回 -30002 且不触库
	for _, tok := range []pncontext.TokenInfo{nil, adminTok} {
		if res := callMyProfileAct(t, db, tok, (*MyProfileCont).Page_edit, `{"name":"张三","remark":"简介"}`); res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非用户令牌调用 myprofile edit 应返回 -30002，实际 %d", res.Code)
		}
		if res := callMyProfileAct(t, db, tok, (*MyProfileCont).Page_setavatar, `{"avatar":"data:image/png;base64,iVBORw0KGgo="}`); res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非用户令牌调用 myprofile setavatar 应返回 -30002，实际 %d", res.Code)
		}
		if res := callMyProfileAct(t, db, tok, (*MyProfileCont).Page_logs, `{}`); res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非用户令牌调用 myprofile logs 应返回 -30002，实际 %d", res.Code)
		}
	}
	if len(st.execs) != 0 || len(st.queries) != 0 {
		t.Fatalf("拦截非用户令牌前不应触库: execs=%d queries=%d", len(st.execs), len(st.queries))
	}

	// 2. 普通用户修改昵称与简介（仅更新 name 与 remark）
	resEdit := callMyProfileAct(t, db, userTok, (*MyProfileCont).Page_edit, `{"name":" 李四 ","remark":"企业客户联系人"}`)
	if resEdit.Code != 0 {
		t.Fatalf("用户 edit 期望成功，实际 code=%d msg=%q", resEdit.Code, resEdit.Message)
	}
	if len(st.execs) != 1 || !strings.Contains(st.execs[0].query, "UPDATE db_sys_users SET name=$1, remark=$2") {
		t.Fatalf("用户 edit SQL 异常: %v", st.execs)
	}
	if args := st.execs[0].args; len(args) != 3 || args[0] != "李四" || args[1] != "企业客户联系人" || args[2] != "10001" {
		t.Fatalf("用户 edit SQL 参数异常: %#v", args)
	}

	// 3. 普通用户更新头像：拦截 SVG，放行合法 PNG base64
	if bad := callMyProfileAct(t, db, userTok, (*MyProfileCont).Page_setavatar, `{"avatar":"data:image/svg+xml;base64,PHN2Zy8+"}`); bad.Code != utils.Resp_code_paramParsel20002 {
		t.Fatalf("SVG 头像应当被拦截返回 -20002，实际 %d", bad.Code)
	}
	okAvatar := callMyProfileAct(t, db, userTok, (*MyProfileCont).Page_setavatar, `{"avatar":"data:image/png;base64,iVBORw0KGgo="}`)
	if okAvatar.Code != 0 {
		t.Fatalf("合法 PNG 头像期望成功，实际 code=%d msg=%q", okAvatar.Code, okAvatar.Message)
	}

	// 4. 普通用户查询本人安全日志：必须强制绑定 user_type=2 与本人 user_id
	resLogs := callMyProfileAct(t, db, userTok, (*MyProfileCont).Page_logs, `{"currentPage":1,"pageSize":10}`)
	if resLogs.Code != 0 {
		t.Fatalf("用户 logs 期望成功，实际 code=%d msg=%q", resLogs.Code, resLogs.Message)
	}
	if len(st.queries) < 2 {
		t.Fatalf("期望执行 COUNT 与列表查询，实际 %d 次", len(st.queries))
	}
	for _, q := range st.queries {
		if len(q.args) < 2 || q.args[0] != sysmodels.UserTypeUser || q.args[1] != "10001" {
			t.Fatalf("用户日志查询未正确限定 user_type=2 与 user_id=10001: args=%#v", q.args)
		}
	}
}

// TestMyProfilePassword 验证普通用户登录密码自助修改全流程：
// 非用户令牌拒绝、原密码校验与防爆破限流、新密码 bcrypt 慢哈希落库及 CAS 并发冲突拒绝。
func TestMyProfilePassword(t *testing.T) {
	const (
		oldMD5     = "11111111111111111111111111111111"
		wrongMD5   = "22222222222222222222222222222222"
		newMD5     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		userIDOk   = "pwd-user-ok"
		userIDLock = "pwd-user-lock"
	)
	t.Cleanup(func() {
		authservice.UserPwdReset(userIDOk)
		authservice.UserPwdReset(userIDLock)
	})

	oldHash, err := utils.HashPassword(oldMD5)
	if err != nil {
		t.Fatalf("生成测试登录密码哈希失败: %v", err)
	}

	st := &myProfileSQLState{
		storedLoginPwd:     oldHash,
		updateRowsAffected: 1,
	}
	db := &myProfileMockDB{state: st}

	adminTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeAdmin, UserId: "superadmin"}
	okTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeUser, UserId: userIDOk}
	lockTok := &sysmodels.SysTokenList{UserType: sysmodels.UserTypeUser, UserId: userIDLock}

	if res := callMyProfileAct(t, db, adminTok, (*MyProfileCont).Page_password, `{"old_password":"`+oldMD5+`","new_password":"`+newMD5+`"}`); res.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("管理员令牌应返回 -30002，实际 %d", res.Code)
	}
	if res := callMyProfileAct(t, db, okTok, (*MyProfileCont).Page_password, `{"old_password":"`+wrongMD5+`","new_password":"`+newMD5+`"}`); res.Code != utils.Resp_code_OptFail90002 {
		t.Fatalf("原密码错误应返回 -90002，实际 %d", res.Code)
	}
	okRes := callMyProfileAct(t, db, okTok, (*MyProfileCont).Page_password, `{"old_password":"`+oldMD5+`","new_password":"`+newMD5+`"}`)
	if okRes.Code != 0 {
		t.Fatalf("修改登录密码期望成功，实际 code=%d msg=%q", okRes.Code, okRes.Message)
	}
	if len(st.execs) != 1 || !strings.Contains(st.execs[0].query, "update db_sys_users set password=$1") {
		t.Fatalf("修改登录密码 SQL 异常: %#v", st.execs)
	}
	savedHash, _ := st.execs[0].args[0].(string)
	if ok, _ := utils.VerifyPassword(savedHash, newMD5); !ok {
		t.Fatal("入库登录密码 bcrypt 与提交摘要不匹配")
	}

	st.mu.Lock()
	st.updateRowsAffected = 0
	st.mu.Unlock()
	if res := callMyProfileAct(t, db, okTok, (*MyProfileCont).Page_password, `{"old_password":"`+oldMD5+`","new_password":"`+newMD5+`"}`); res.Code != utils.Resp_code_OptFail90002 {
		t.Fatalf("CAS 冲突应返回 -90002，实际 %d", res.Code)
	}

	st.mu.Lock()
	st.updateRowsAffected = 1
	st.mu.Unlock()
	for i := 1; i <= 5; i++ {
		if res := callMyProfileAct(t, db, lockTok, (*MyProfileCont).Page_password, `{"old_password":"`+wrongMD5+`","new_password":"`+newMD5+`"}`); res.Code != utils.Resp_code_OptFail90002 {
			t.Fatalf("第 %d 次错原密码应返回 -90002，实际 %d", i, res.Code)
		}
	}
	if res := callMyProfileAct(t, db, lockTok, (*MyProfileCont).Page_password, `{"old_password":"`+oldMD5+`","new_password":"`+newMD5+`"}`); res.Code != utils.Resp_code_loginFail10041 {
		t.Fatalf("连错 5 次后应锁定返回 -10041，实际 %d", res.Code)
	}
}
