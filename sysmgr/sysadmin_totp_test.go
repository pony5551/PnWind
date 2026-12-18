// 文件职责：测试管理员管理页重置两步验证（SysAdminCont.Page_resettotp / SysAdminService.ResetTotp）、
// 管理员列表两步验证状态与脱敏输出（Page_list 的 totp_on / auth_src），以及种子文件 0002_seed_data.sql 权限契约。
package sysmgr

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"
)

// -------------------------------------------------------------------------
// 轻量隔离内存 SQL 驱动（按用例独立 Connector，无全局共享，完整兼容 -race）
// -------------------------------------------------------------------------

type totpTargetRow struct {
	UserId     string
	DeptId     int64
	AuthSrc    string
	TotpSecret string
	DeletedAt  *time.Time
	Roles      string // PostgreSQL text[] 字面量，例如 "{r_Op}"
}

type totpListRow struct {
	Id        int64
	UserId    string
	Username  string
	RealName  string
	Gender    int16
	Avatar    string
	DeptId    int64
	Roles     string
	Phone     string
	Email     string
	Status    int64
	Remark    string
	AuthSrc   string
	TotpOn    bool
	CreatedAt time.Time
	DeletedAt *time.Time
}

type totpSQLState struct {
	mu sync.Mutex

	// 目标管理员与权限上下文桩数据
	targetNoRows     bool
	target           totpTargetRow
	callerDeptID     int64
	allowedDepts     []int64
	roleMenus        map[string]string // role_code -> PostgreSQL text[] 字面量
	listRows         []totpListRow
	trustedDeleteErr error
	tokenDeleteErr   error
	kickedUserIDs    []string

	// 执行轨迹记录（覆盖 QueryContext 与 ExecContext 两侧）
	ops          []string // 所有 SQL 按执行先后记录
	writes       []string // 所有 UPDATE / DELETE 语句（含 DELETE ... RETURNING）
	listQueries  []string
	txBegun      int
	txCommitted  int
	txRolledBack int
}

type totpSQLConnector struct {
	state *totpSQLState
}

func (c *totpSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &totpSQLConn{state: c.state}, nil
}

func (c *totpSQLConnector) Driver() driver.Driver { return totpSQLDriver{} }

type totpSQLDriver struct{}

func (totpSQLDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unused: use sql.OpenDB with totpSQLConnector")
}

type totpSQLConn struct {
	state *totpSQLState
}

func (c *totpSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *totpSQLConn) Close() error                        { return nil }

func (c *totpSQLConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *totpSQLConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.state.mu.Lock()
	c.state.txBegun++
	c.state.mu.Unlock()
	return &totpSQLTx{state: c.state}, nil
}

func (c *totpSQLConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	c.state.ops = append(c.state.ops, query)
	upper := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(upper, "UPDATE ") || strings.HasPrefix(upper, "DELETE ") {
		c.state.writes = append(c.state.writes, query)
	}
	trustedErr := c.state.trustedDeleteErr
	c.state.mu.Unlock()

	if strings.Contains(query, "DELETE FROM db_sys_trusted") && trustedErr != nil {
		return nil, trustedErr
	}
	return driver.RowsAffected(1), nil
}

func (c *totpSQLConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	c.state.ops = append(c.state.ops, query)
	upper := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(upper, "UPDATE ") || strings.HasPrefix(upper, "DELETE ") {
		c.state.writes = append(c.state.writes, query)
	}
	noRows := c.state.targetNoRows
	target := c.state.target
	callerDeptID := c.state.callerDeptID
	allowedDepts := append([]int64(nil), c.state.allowedDepts...)
	roleMenus := make(map[string]string, len(c.state.roleMenus))
	for k, v := range c.state.roleMenus {
		roleMenus[k] = v
	}
	listRows := append([]totpListRow(nil), c.state.listRows...)
	tokenErr := c.state.tokenDeleteErr
	kicked := append([]string(nil), c.state.kickedUserIDs...)
	if strings.Contains(query, "AS totp_on") {
		c.state.listQueries = append(c.state.listQueries, query)
	}
	c.state.mu.Unlock()

	switch {
	case strings.Contains(query, "SELECT user_id, dept_id, auth_src, totp_secret, deleted_at FROM db_sys_admin"):
		cols := []string{"user_id", "dept_id", "auth_src", "totp_secret", "deleted_at"}
		if noRows {
			return &totpSQLRows{cols: cols}, nil
		}
		var delVal driver.Value
		if target.DeletedAt != nil {
			delVal = *target.DeletedAt
		}
		return &totpSQLRows{
			cols: cols,
			data: [][]driver.Value{{target.UserId, target.DeptId, target.AuthSrc, target.TotpSecret, delVal}},
		}, nil

	case strings.Contains(query, "SELECT user_id, roles FROM db_sys_admin"):
		cols := []string{"user_id", "roles"}
		if noRows {
			return &totpSQLRows{cols: cols}, nil
		}
		roles := target.Roles
		if roles == "" {
			roles = "{}"
		}
		return &totpSQLRows{
			cols: cols,
			data: [][]driver.Value{{target.UserId, roles}},
		}, nil

	case strings.Contains(query, "SELECT menuset FROM db_sys_role"):
		data := make([][]driver.Value, 0, len(roleMenus))
		for _, ms := range roleMenus {
			data = append(data, []driver.Value{ms})
		}
		return &totpSQLRows{cols: []string{"menuset"}, data: data}, nil

	case strings.Contains(query, "SELECT dept_id FROM db_sys_admin"):
		return &totpSQLRows{cols: []string{"dept_id"}, data: [][]driver.Value{{callerDeptID}}}, nil

	case strings.Contains(query, "WITH RECURSIVE sub"):
		data := make([][]driver.Value, 0, len(allowedDepts))
		for _, d := range allowedDepts {
			data = append(data, []driver.Value{d})
		}
		return &totpSQLRows{cols: []string{"id"}, data: data}, nil

	case strings.Contains(query, "DELETE FROM db_sys_tokenlist"):
		if tokenErr != nil {
			return nil, tokenErr
		}
		data := make([][]driver.Value, 0, len(kicked))
		for _, uid := range kicked {
			data = append(data, []driver.Value{uid})
		}
		return &totpSQLRows{cols: []string{"user_id"}, data: data}, nil

	case strings.Contains(query, "SELECT COUNT(*) FROM db_sys_admin"):
		return &totpSQLRows{cols: []string{"count"}, data: [][]driver.Value{{int64(len(listRows))}}}, nil

	case strings.Contains(query, "AS totp_on"):
		cols := []string{
			"id", "user_id", "username", "real_name", "gender", "avatar", "dept_id",
			"roles", "phone", "email", "status", "remark", "auth_src",
			"totp_on", "created_at", "deleted_at",
		}
		data := make([][]driver.Value, 0, len(listRows))
		for _, r := range listRows {
			var delVal driver.Value
			if r.DeletedAt != nil {
				delVal = *r.DeletedAt
			}
			roles := r.Roles
			if roles == "" {
				roles = "{}"
			}
			data = append(data, []driver.Value{
				r.Id, r.UserId, r.Username, r.RealName, int64(r.Gender), r.Avatar, r.DeptId,
				roles, r.Phone, r.Email, r.Status, r.Remark, r.AuthSrc,
				r.TotpOn, r.CreatedAt, delVal,
			})
		}
		return &totpSQLRows{cols: cols, data: data}, nil

	default:
		return &totpSQLRows{cols: []string{"v"}}, nil
	}
}

type totpSQLTx struct {
	state *totpSQLState
}

func (t *totpSQLTx) Commit() error {
	t.state.mu.Lock()
	t.state.txCommitted++
	t.state.mu.Unlock()
	return nil
}

func (t *totpSQLTx) Rollback() error {
	t.state.mu.Lock()
	t.state.txRolledBack++
	t.state.mu.Unlock()
	return nil
}

type totpSQLRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *totpSQLRows) Columns() []string { return r.cols }
func (r *totpSQLRows) Close() error      { return nil }
func (r *totpSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func openTotpTestDB(t *testing.T, st *totpSQLState) (*sqlx.DB, *totpSQLState) {
	t.Helper()
	if st == nil {
		st = &totpSQLState{}
	}
	rawDB := sql.OpenDB(&totpSQLConnector{state: st})
	t.Cleanup(func() { _ = rawDB.Close() })
	return sqlx.NewDb(rawDB, "postgres"), st
}

// callSysAdminAct 通过真实 Fiber 路由与 utils.ErrorHandler 调用 SysAdminCont 的指定方法，返回解析后的响应与原始 JSON 字节。
func callSysAdminAct(
	t *testing.T,
	db *sqlx.DB,
	tok pncontext.TokenInfo,
	fn func(*SysAdminCont, *pncontext.PnContext) error,
	body string,
) (pncontext.Resp, []byte) {
	t.Helper()
	cont := &SysAdminCont{}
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
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatalf("执行测试请求失败: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应体失败: %v", err)
	}
	var out pncontext.Resp
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解码响应体失败: %v, body=%s", err, string(raw))
	}
	return out, raw
}

func superAdminToken() *models.SysTokenList {
	return &models.SysTokenList{
		UserType: models.UserTypeAdmin,
		UserId:   utils.SuperAdminUserID,
		Roles:    database.StringArray{utils.SuperAdminRoleCode},
	}
}

func subAdminToken(userId string, menus ...string) *models.SysTokenList {
	return &models.SysTokenList{
		UserType:    models.UserTypeAdmin,
		UserId:      userId,
		Roles:       database.StringArray{"r_SubMgr"},
		UserMenuSet: database.StringArray(menus),
	}
}

// lockTotpAccount 连续向指定账号提交错误验证码直至触发 -10039 锁定态，用于验证 ResetTotp 是否清除内存锁定。
func lockTotpAccount(t *testing.T, userId, secret string) {
	t.Helper()
	// 连续提交 5 次非法长度或错误码必然进入锁定态（totpMatch 对非 6 位直接判错，零概率撞码）
	for i := 0; i < 5; i++ {
		rc := authservice.TotpCheck(userId, secret, "bad")
		if i < 4 && rc != utils.Resp_code_loginFail10037 {
			t.Fatalf("预置锁定第 %d 次期望 %d，got %d", i+1, utils.Resp_code_loginFail10037, rc)
		}
		if i == 4 && rc != utils.Resp_code_loginFail10039 {
			t.Fatalf("预置锁定第 5 次期望 %d，got %d", utils.Resp_code_loginFail10039, rc)
		}
	}
}

// TestSysAdminResetTotpBindingValidation 验证 Page_resettotp 参数绑定拒绝 id <= 0、缺少 id 及非法 JSON，且不开启任何数据库事务。
func TestSysAdminResetTotpBindingValidation(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantCode int
	}{
		{name: "id为零", body: `{"id":0}`, wantCode: utils.Resp_code_paramParsel20002},
		{name: "id为负数", body: `{"id":-5}`, wantCode: utils.Resp_code_paramParsel20002},
		{name: "缺少id", body: `{}`, wantCode: utils.Resp_code_paramParsel20002},
		{name: "非法JSON", body: `{`, wantCode: utils.Resp_code_paramParsel20001},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, st := openTotpTestDB(t, nil)
			res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, tc.body)
			if res.Code != tc.wantCode {
				t.Fatalf("%s: 期望 code=%d，实际 code=%d msg=%q", tc.name, tc.wantCode, res.Code, res.Message)
			}
			if st.txBegun != 0 || len(st.ops) != 0 {
				t.Fatalf("%s: 参数校验失败前不应开启事务或执行 SQL，txBegun=%d ops=%v", tc.name, st.txBegun, st.ops)
			}
		})
	}
}

// TestSysAdminResetTotpSecurityGuards 验证重置两步验证的全部权限与业务前置守卫，
// 确保所有拒绝场景均回滚事务且不产生任何 UPDATE/DELETE 写入。
func TestSysAdminResetTotpSecurityGuards(t *testing.T) {
	now := time.Now()
	secret := authservice.NewTotpSecret()

	t.Run("普通管理员禁止重置本人2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			target: totpTargetRow{UserId: "u_mgr", DeptId: 10, TotpSecret: secret, Roles: "{r_SubMgr}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":10}`)
		if res.Code != utils.Resp_code_authFail30002 || !strings.Contains(res.Message, "不能在此重置自己的两步验证") {
			t.Fatalf("自重置期望 -30002 明确提示，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 || st.txRolledBack != 1 {
			t.Fatalf("拒绝场景不得执行写入或提交事务，writes=%v committed=%d rolledBack=%d", st.writes, st.txCommitted, st.txRolledBack)
		}
	})

	t.Run("superadmin亦禁止通过后台重置本人2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			target: totpTargetRow{UserId: utils.SuperAdminUserID, DeptId: 1, TotpSecret: secret, Roles: "{r_AdminSuper}"},
		})
		res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":1}`)
		if res.Code != utils.Resp_code_authFail30002 || !strings.Contains(res.Message, "不能在此重置自己的两步验证") {
			t.Fatalf("superadmin 自重置期望 -30002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("superadmin 自重置不得执行写入，writes=%v committed=%d", st.writes, st.txCommitted)
		}
	})

	t.Run("非超管禁止重置superadmin的2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID: 1,
			allowedDepts: []int64{1, 2},
			target:       totpTargetRow{UserId: utils.SuperAdminUserID, DeptId: 1, TotpSecret: secret, Roles: "{r_AdminSuper}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":1}`)
		if res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非超管重置 superadmin 期望 -30002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("拒绝场景不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("非超管禁止重置持有r_AdminSuper角色账号的2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID: 10,
			allowedDepts: []int64{10},
			target:       totpTargetRow{UserId: "u_super_role", DeptId: 10, TotpSecret: secret, Roles: "{r_AdminSuper}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":20}`)
		if res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非超管重置 r_AdminSuper 账号期望 -30002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("拒绝场景不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("非超管禁止重置高权限角色账号的2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID: 10,
			allowedDepts: []int64{10, 11},
			target:       totpTargetRow{UserId: "u_boss", DeptId: 10, TotpSecret: secret, Roles: "{r_Boss}"},
			roleMenus:    map[string]string{"r_Boss": "{m_sysadmin:resettotp,m_sysrole:del}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp", "m_sysadmin:list")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":21}`)
		if res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("非超管重置高权限账号期望 -30002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("拒绝场景不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("非超管禁止重置超出部门DataScope账号的2FA", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID: 10,
			allowedDepts: []int64{10, 11},
			target:       totpTargetRow{UserId: "u_other_dept", DeptId: 99, TotpSecret: secret, Roles: "{r_Op}"},
			roleMenus:    map[string]string{"r_Op": "{m_sysadmin:list}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp", "m_sysadmin:list")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":22}`)
		if res.Code != utils.Resp_code_authFail30002 || !strings.Contains(res.Message, "部门范围") {
			t.Fatalf("跨部门重置期望 -30002 部门提示，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("拒绝场景不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("跨部门探测已删除账号优先返回越权而非泄露删除态", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID: 10,
			allowedDepts: []int64{10, 11},
			target:       totpTargetRow{UserId: "u_other_del", DeptId: 99, TotpSecret: secret, DeletedAt: &now, Roles: "{r_Op}"},
			roleMenus:    map[string]string{"r_Op": "{m_sysadmin:list}"},
		})
		tok := subAdminToken("u_mgr", "m_sysadmin:resettotp", "m_sysadmin:list")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":23}`)
		if res.Code != utils.Resp_code_authFail30002 {
			t.Fatalf("跨部门探测已删除账号应返回 -30002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 {
			t.Fatalf("拒绝场景不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("管理员不存在", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{targetNoRows: true})
		res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":999}`)
		if res.Code != utils.Resp_code_paramParsel20002 || !strings.Contains(res.Message, "管理员不存在") {
			t.Fatalf("不存在账号期望 -20002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("不存在账号不得执行写入，writes=%v", st.writes)
		}
	})

	t.Run("已删除管理员拒绝重置", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			target: totpTargetRow{UserId: "u_deleted", DeptId: 1, TotpSecret: secret, DeletedAt: &now, Roles: "{r_Op}"},
		})
		res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":30}`)
		if res.Code != utils.Resp_code_paramParsel20002 || !strings.Contains(res.Message, "已删除的管理员") {
			t.Fatalf("已删除管理员期望 -20002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("已删除管理员不得执行 UPDATE/DELETE，writes=%v", st.writes)
		}
	})

	for _, src := range []string{"ldap", "oidc"} {
		t.Run("外部登录账号拒绝重置_"+src, func(t *testing.T) {
			db, st := openTotpTestDB(t, &totpSQLState{
				target: totpTargetRow{UserId: "u_ext_" + src, DeptId: 1, AuthSrc: src, TotpSecret: secret, Roles: "{r_Op}"},
			})
			res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":31}`)
			if res.Code != utils.Resp_code_paramParsel20002 || !strings.Contains(res.Message, "外部登录账号") {
				t.Fatalf("外部账号(%s)期望 -20002，实际 code=%d msg=%q", src, res.Code, res.Message)
			}
			if len(st.writes) != 0 || st.txCommitted != 0 {
				t.Fatalf("外部账号(%s)不得执行 UPDATE/DELETE，writes=%v", src, st.writes)
			}
		})
	}

	t.Run("未开启两步验证账号拒绝重置且不踢线", func(t *testing.T) {
		db, st := openTotpTestDB(t, &totpSQLState{
			target: totpTargetRow{UserId: "u_no_totp", DeptId: 1, AuthSrc: "", TotpSecret: "", Roles: "{r_Op}"},
		})
		res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":32}`)
		if res.Code != utils.Resp_code_paramParsel20002 || !strings.Contains(res.Message, "未开启两步验证") {
			t.Fatalf("未开启 2FA 期望 -20002，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if len(st.writes) != 0 || st.txCommitted != 0 {
			t.Fatalf("未开启 2FA 不得执行 UPDATE/DELETE，writes=%v", st.writes)
		}
	})
}

// TestSysAdminResetTotpSuccessAndRollback 验证正常重置的单事务 SQL 原子顺序、提交后解锁内存 TOTP 与踢断 WS，
// 以及事务中途失败回滚时绝不误触发内存解锁与 WS 踢线。
func TestSysAdminResetTotpSuccessAndRollback(t *testing.T) {
	t.Run("正常重置按序执行并在提交后解锁与踢线", func(t *testing.T) {
		targetUID := "u_totp_reset_ok"
		secret := authservice.NewTotpSecret()
		t.Cleanup(func() { authservice.TotpReset(targetUID) })

		// 预置目标账号处于 5 次输错后的内存锁定态（-10039）
		lockTotpAccount(t, targetUID, secret)

		var kickedMu sync.Mutex
		var kickedGot []string
		utils.SetKickUsersHook(func(uids []string) {
			kickedMu.Lock()
			kickedGot = append(kickedGot, uids...)
			kickedMu.Unlock()
		})
		t.Cleanup(func() { utils.SetKickUsersHook(nil) })

		db, st := openTotpTestDB(t, &totpSQLState{
			callerDeptID:  10,
			allowedDepts:  []int64{10, 11},
			target:        totpTargetRow{UserId: targetUID, DeptId: 11, AuthSrc: "", TotpSecret: secret, Roles: "{r_Op}"},
			roleMenus:     map[string]string{"r_Op": "{m_sysadmin:list}"},
			kickedUserIDs: []string{targetUID},
		})
		// 同部门范围内拥有不低于目标角色权限的普通管理员执行重置
		tok := subAdminToken("u_dept_mgr", "m_sysadmin:resettotp", "m_sysadmin:list")
		res, _ := callSysAdminAct(t, db, tok, (*SysAdminCont).Page_resettotp, `{"id":42}`)
		if res.Code != 0 {
			t.Fatalf("正常重置应成功，实际 code=%d msg=%q", res.Code, res.Message)
		}
		if !strings.Contains(res.Message, "已重置该管理员的两步验证") {
			t.Fatalf("成功提示异常: %q", res.Message)
		}
		if st.txBegun != 1 || st.txCommitted != 1 || st.txRolledBack != 0 {
			t.Fatalf("期望单事务提交一次，txBegun=%d committed=%d rolledBack=%d", st.txBegun, st.txCommitted, st.txRolledBack)
		}

		// 核验单事务内严格顺序：FOR UPDATE -> UPDATE totp_secret -> DELETE db_sys_trusted -> DELETE db_sys_tokenlist
		if len(st.ops) == 0 || !strings.Contains(st.ops[0], "FOR UPDATE") {
			t.Fatalf("事务首条 SQL 必须为 FOR UPDATE 行锁读取，ops=%v", st.ops)
		}
		if len(st.writes) != 3 {
			t.Fatalf("期望 3 条原子写操作（UPDATE + DELETE trusted + DELETE tokenlist），实际 %d 条: %v", len(st.writes), st.writes)
		}
		if !strings.Contains(st.writes[0], "UPDATE db_sys_admin SET totp_secret = ''") {
			t.Fatalf("第 1 条写语句应为清空 totp_secret，实际: %s", st.writes[0])
		}
		if !strings.Contains(st.writes[1], "DELETE FROM db_sys_trusted") {
			t.Fatalf("第 2 条写语句应为清理 db_sys_trusted，实际: %s", st.writes[1])
		}
		if !strings.Contains(st.writes[2], "DELETE FROM db_sys_tokenlist") {
			t.Fatalf("第 3 条写语句应为吊销 db_sys_tokenlist，实际: %s", st.writes[2])
		}

		// 核验事务提交后已调用 authservice.TotpReset：内存锁定态已解除（返回 -10037 而非 -10039）
		if rc := authservice.TotpCheck(targetUID, secret, "bad"); rc != utils.Resp_code_loginFail10037 {
			t.Fatalf("重置后内存锁定应已解除（非法码应返回 %d 而非锁定码 %d），got %d",
				utils.Resp_code_loginFail10037, utils.Resp_code_loginFail10039, rc)
		}

		// 核验事务提交后已通知踢断 WebSocket
		kickedMu.Lock()
		gotKicked := append([]string(nil), kickedGot...)
		kickedMu.Unlock()
		if len(gotKicked) != 1 || gotKicked[0] != targetUID {
			t.Fatalf("NotifyKickUsers 期望收到 [%q]，实际 %v", targetUID, gotKicked)
		}
	})

	t.Run("事务失败回滚时不得解锁内存TOTP也不得踢断WS", func(t *testing.T) {
		targetUID := "u_totp_reset_rollback"
		secret := authservice.NewTotpSecret()
		t.Cleanup(func() { authservice.TotpReset(targetUID) })

		lockTotpAccount(t, targetUID, secret)

		var kickCalls int
		utils.SetKickUsersHook(func(_ []string) { kickCalls++ })
		t.Cleanup(func() { utils.SetKickUsersHook(nil) })

		db, st := openTotpTestDB(t, &totpSQLState{
			target:           totpTargetRow{UserId: targetUID, DeptId: 1, AuthSrc: "", TotpSecret: secret, Roles: "{r_Op}"},
			trustedDeleteErr: errors.New("mock trusted delete failed"),
			kickedUserIDs:    []string{targetUID},
		})
		res, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, `{"id":43}`)
		if res.Code == 0 {
			t.Fatalf("事务内删除 db_sys_trusted 失败时不应返回成功")
		}
		if st.txCommitted != 0 || st.txRolledBack != 1 {
			t.Fatalf("失败场景必须回滚事务，committed=%d rolledBack=%d", st.txCommitted, st.txRolledBack)
		}
		if kickCalls != 0 {
			t.Fatalf("事务回滚时严禁调用 NotifyKickUsers，实际调用 %d 次", kickCalls)
		}
		// 内存锁定必须保持（仍返回 -10039）
		if rc := authservice.TotpCheck(targetUID, secret, "bad"); rc != utils.Resp_code_loginFail10039 {
			t.Fatalf("事务回滚后内存锁定应保持 %d，实际 got %d", utils.Resp_code_loginFail10039, rc)
		}
	})
}

// TestSysAdminListTotpOnAndNoSecretLeak 验证 Page_list 返回 totp_on（true/false）与 auth_src，
// 且查询与 JSON 响应均绝不包含明文 totp_secret 字段。
func TestSysAdminListTotpOnAndNoSecretLeak(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	db, st := openTotpTestDB(t, &totpSQLState{
		listRows: []totpListRow{
			{
				Id: 1, UserId: "u1", Username: "alice", RealName: "本地开启2FA",
				Gender: 0, DeptId: 1, Roles: "{r_AdminSystem}", Status: 1,
				AuthSrc: "", TotpOn: true, CreatedAt: now,
			},
			{
				Id: 2, UserId: "u2", Username: "bob", RealName: "外部OIDC账号",
				Gender: 1, DeptId: 2, Roles: "{r_Op}", Status: 1,
				AuthSrc: "oidc", TotpOn: false, CreatedAt: now,
			},
		},
	})

	res, raw := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_list, `{"pageSize":20,"currentPage":1}`)
	if res.Code != 0 {
		t.Fatalf("Page_list 失败: code=%d msg=%q", res.Code, res.Message)
	}
	// 1. 核验 SQL 仅计算布尔列 totp_on 与 auth_src
	if len(st.listQueries) != 1 {
		t.Fatalf("期望执行 1 条列表查询，实际 %d 条", len(st.listQueries))
	}
	q := st.listQueries[0]
	if !strings.Contains(q, "auth_src") || !strings.Contains(q, "totp_secret <> '' AS totp_on") {
		t.Fatalf("列表查询 SQL 未按契约包含 auth_src 与 totp_on: %s", q)
	}
	// 2. 核验 JSON 响应体绝不出现 totp_secret 键
	if strings.Contains(string(raw), "totp_secret") {
		t.Fatalf("Page_list 响应体禁止暴露 totp_secret 字段: %s", string(raw))
	}
	// 3. 解码列表内容校验字段值
	var payload struct {
		Code int `json:"code"`
		Data struct {
			List  []models.SysAdmin `json:"list"`
			Total int64             `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("解析列表响应失败: %v", err)
	}
	if payload.Data.Total != 2 || len(payload.Data.List) != 2 {
		t.Fatalf("列表条数异常: total=%d len=%d", payload.Data.Total, len(payload.Data.List))
	}
	if !payload.Data.List[0].TotpOn || payload.Data.List[0].AuthSrc != "" {
		t.Fatalf("第 1 行期望 totp_on=true auth_src=\"\"，实际 %+v", payload.Data.List[0])
	}
	if payload.Data.List[1].TotpOn || payload.Data.List[1].AuthSrc != "oidc" {
		t.Fatalf("第 2 行期望 totp_on=false auth_src=\"oidc\"，实际 %+v", payload.Data.List[1])
	}
}

// TestSeedDataContainsResetTotpMenuAndRoles 验证 sql/0002_seed_data.sql 种子契约：
//   - 按钮行 id=56 归属 parent_id=19、menu_class=0、menu_type=3、name=m_sysadmin:resettotp、loged=true；
//   - 仅管理端角色 r_AdminSuper / r_AdminSystem 包含 m_sysadmin:resettotp，绝不混入 parent_id=2 用户角色；
//   - 保留序列同步语句 setval('db_sys_menus_id_seq', ...)。
func TestSeedDataContainsResetTotpMenuAndRoles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "sql", "0002_seed_data.sql"))
	if err != nil {
		t.Fatalf("读取 sql/0002_seed_data.sql 失败: %v", err)
	}
	content := string(raw)

	var foundMenu56, foundSuper, foundSystem, foundSetval bool
	for _, line := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case strings.Contains(trim, "'m_sysadmin:resettotp'") && strings.HasPrefix(trim, "INSERT INTO db_sys_menus "):
			foundMenu56 = true
			for _, must := range []string{
				"VALUES ('56', '0', '3', '19', '重置两步验证', 'm_sysadmin:resettotp'",
				`'"m_sysadmin:resettotp"'`,
				"'true', 'false', 'false', 'false', 'true', 'false', 'true'",
			} {
				if !strings.Contains(trim, must) {
					t.Fatalf("按钮 56 种子行缺少预期片段 %q: %s", must, trim)
				}
			}
		case strings.HasPrefix(trim, "INSERT INTO db_sys_role "):
			if strings.Contains(trim, "'r_AdminSuper'") {
				foundSuper = strings.Contains(trim, "m_sysadmin:resettotp")
			}
			if strings.Contains(trim, "'r_AdminSystem'") {
				foundSystem = strings.Contains(trim, "m_sysadmin:resettotp")
			}
			// 严禁任何 parent_id = 2 的用户角色混入管理员重置两步验证权限
			if strings.Contains(trim, ", '2', ") && strings.Contains(trim, "m_sysadmin:resettotp") {
				t.Fatalf("用户角色（parent_id=2）禁止混入 m_sysadmin:resettotp: %s", trim)
			}
		case trim == "SELECT setval('db_sys_menus_id_seq', (SELECT max(id) FROM db_sys_menus));":
			foundSetval = true
		}
	}

	if !foundMenu56 {
		t.Fatal("sql/0002_seed_data.sql 缺少 id=56 的 m_sysadmin:resettotp 按钮种子行")
	}
	if !foundSuper || !foundSystem {
		t.Fatalf("管理角色种子缺少 m_sysadmin:resettotp: r_AdminSuper=%v r_AdminSystem=%v", foundSuper, foundSystem)
	}
	if !foundSetval {
		t.Fatal("sql/0002_seed_data.sql 缺少 db_sys_menus_id_seq 的 setval 语句")
	}
}

// TestSeedDataImportAndResetTotpPG 在临时隔离 schema 中实测空库导入 0001_create_tables.sql 与 0002_seed_data.sql，
// 验证 m_sysadmin:resettotp 种子行与角色权限、真实 PostgreSQL 下的 Page_list / Page_resettotp 原子落库，
// 以及存量库升级脚本（若存在）的幂等性。需要设置环境变量 PNWIND_TEST_DSN，未设置时自动跳过。
func TestSeedDataImportAndResetTotpPG(t *testing.T) {
	rawDSN := os.Getenv("PNWIND_TEST_DSN")
	if rawDSN == "" {
		t.Skip("未设置 PNWIND_TEST_DSN，跳过空库种子导入与 PostgreSQL 集成测试")
	}

	schema := fmt.Sprintf("tmp_sysadmin_totp_%d", time.Now().UnixNano()%1_000_000_000)
	u, err := url.Parse(rawDSN)
	if err != nil {
		t.Fatal("PNWIND_TEST_DSN 格式非法（内容不输出）")
	}
	q := u.Query()
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable")
	}
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	db, err := sqlx.Open("pgx", u.String())
	if err != nil {
		t.Fatal("打开数据库连接失败（连接串不输出）")
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatal("连接测试数据库失败（连接串不输出）")
	}

	if _, err := db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE"); err != nil {
		t.Fatalf("清理临时 schema 失败: %v", err)
	}
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("创建临时 schema 失败: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE") })

	// 1. 空库顺序导入 0001_create_tables.sql 与 0002_seed_data.sql
	for _, rel := range []string{"0001_create_tables.sql", "0002_seed_data.sql"} {
		sqlBytes, err := os.ReadFile(filepath.Join("..", "sql", rel))
		if err != nil {
			t.Fatalf("读取 sql/%s 失败: %v", rel, err)
		}
		if _, err := db.Exec(string(sqlBytes)); err != nil {
			t.Fatalf("在临时空 schema 导入 sql/%s 失败: %v", rel, err)
		}
	}

	// 2. 核验 m_sysadmin:resettotp 按钮行
	var menuRow struct {
		Id        int64  `db:"id"`
		MenuClass int16  `db:"menu_class"`
		MenuType  int16  `db:"menu_type"`
		ParentId  int64  `db:"parent_id"`
		Auths     string `db:"auths"`
		Loged     bool   `db:"loged"`
	}
	if err := db.Get(&menuRow, `
		SELECT id, menu_class, menu_type, parent_id, auths::text AS auths, loged
		FROM db_sys_menus
		WHERE name = 'm_sysadmin:resettotp'`); err != nil {
		t.Fatalf("查询 m_sysadmin:resettotp 种子行失败: %v", err)
	}
	if menuRow.Id != 56 || menuRow.ParentId != 19 || menuRow.MenuClass != 0 || menuRow.MenuType != 3 || !menuRow.Loged {
		t.Fatalf("m_sysadmin:resettotp 字段不符预期: %+v", menuRow)
	}
	if menuRow.Auths != `"m_sysadmin:resettotp"` {
		t.Fatalf("m_sysadmin:resettotp auths 不符预期: %q", menuRow.Auths)
	}

	// 3. 核验角色权限归属：仅 r_AdminSuper / r_AdminSystem 拥有，用户角色（parent_id = 2）绝不混入
	var roleRows []struct {
		Code     string               `db:"code"`
		ParentId int64                `db:"parent_id"`
		MenuSet  database.StringArray `db:"menuset"`
	}
	if err := db.Select(&roleRows, "SELECT code, parent_id, menuset FROM db_sys_role"); err != nil {
		t.Fatalf("查询 db_sys_role 失败: %v", err)
	}
	hasRole := map[string]bool{}
	for _, r := range roleRows {
		hasPerm := slices.Contains([]string(r.MenuSet), "m_sysadmin:resettotp")
		if r.Code == "r_AdminSuper" || r.Code == "r_AdminSystem" {
			hasRole[r.Code] = hasPerm
		}
		if r.ParentId == 2 && hasPerm {
			t.Fatalf("用户角色 %s（parent_id=2）禁止混入 m_sysadmin:resettotp", r.Code)
		}
	}
	if !hasRole["r_AdminSuper"] || !hasRole["r_AdminSystem"] {
		t.Fatalf("管理角色缺少 m_sysadmin:resettotp: %+v", hasRole)
	}

	// 4. 在真实 PostgreSQL 上端到端验证 Page_list（totp_on/auth_src/无明文）与 Page_resettotp 原子清理
	targetSecret := authservice.NewTotpSecret()
	var targetID int64
	if err := db.Get(&targetID, `
		INSERT INTO db_sys_admin (user_id, username, password, real_name, gender, dept_id, roles, status, created_ip, totp_secret, auth_src)
		VALUES ('u_pg_totp', 'pg_totp_user', 'hash', '测试管理员', 0, 1, '{r_AdminSystem}', 1, '127.0.0.1', $1, '')
		RETURNING id`, targetSecret); err != nil {
		t.Fatalf("插入测试管理员失败: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO db_sys_trusted (user_id, token_hash, name, ip, expires_at)
		VALUES ('u_pg_totp', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'Chrome', '127.0.0.1', CURRENT_TIMESTAMP + INTERVAL '30 days')`); err != nil {
		t.Fatalf("插入测试受信浏览器失败: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO db_sys_tokenlist (token_id, user_type, user_id, roles, menuset, ip)
		VALUES ('tok_pg_totp', 1, 'u_pg_totp', '{r_AdminSystem}', '{m_sysadmin:list}', '127.0.0.1')`); err != nil {
		t.Fatalf("插入测试令牌失败: %v", err)
	}

	listRes, listRaw := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_list, `{"username":"pg_totp_user","pageSize":20,"currentPage":1}`)
	if listRes.Code != 0 {
		t.Fatalf("PG Page_list 失败: code=%d msg=%q", listRes.Code, listRes.Message)
	}
	if strings.Contains(string(listRaw), "totp_secret") || strings.Contains(string(listRaw), targetSecret) {
		t.Fatalf("PG Page_list 响应泄露了 TOTP 密钥: %s", string(listRaw))
	}
	var listPayload struct {
		Data struct {
			List []models.SysAdmin `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRaw, &listPayload); err != nil {
		t.Fatalf("解析 PG Page_list 响应失败: %v", err)
	}
	if len(listPayload.Data.List) != 1 || !listPayload.Data.List[0].TotpOn || listPayload.Data.List[0].AuthSrc != "" {
		t.Fatalf("PG Page_list 返回行不符预期: %+v", listPayload.Data.List)
	}

	t.Cleanup(func() { authservice.TotpReset("u_pg_totp") })
	resetRes, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, fmt.Sprintf(`{"id":%d}`, targetID))
	if resetRes.Code != 0 {
		t.Fatalf("PG Page_resettotp 失败: code=%d msg=%q", resetRes.Code, resetRes.Message)
	}

	var leftSecret string
	var leftTrusted, leftTokens int
	if err := db.Get(&leftSecret, "SELECT totp_secret FROM db_sys_admin WHERE id = $1", targetID); err != nil {
		t.Fatalf("查询重置后 totp_secret 失败: %v", err)
	}
	if err := db.Get(&leftTrusted, "SELECT COUNT(*) FROM db_sys_trusted WHERE user_id = 'u_pg_totp'"); err != nil {
		t.Fatalf("查询重置后 db_sys_trusted 失败: %v", err)
	}
	if err := db.Get(&leftTokens, "SELECT COUNT(*) FROM db_sys_tokenlist WHERE user_type = 1 AND user_id = 'u_pg_totp'"); err != nil {
		t.Fatalf("查询重置后 db_sys_tokenlist 失败: %v", err)
	}
	if leftSecret != "" || leftTrusted != 0 || leftTokens != 0 {
		t.Fatalf("重置后残留数据未清空: secret=%q trusted=%d tokens=%d", leftSecret, leftTrusted, leftTokens)
	}

	// 二次重复重置应返回"未开启两步验证"
	againRes, _ := callSysAdminAct(t, db, superAdminToken(), (*SysAdminCont).Page_resettotp, fmt.Sprintf(`{"id":%d}`, targetID))
	if againRes.Code != utils.Resp_code_paramParsel20002 || !strings.Contains(againRes.Message, "未开启两步验证") {
		t.Fatalf("二次重置期望 -20002 未开启提示，实际 code=%d msg=%q", againRes.Code, againRes.Message)
	}

	// 5. 若仓库存在存量升级脚本，在临时 schema 模拟升级前状态并连跑两次验证幂等性
	upgradePath := filepath.Join("..", "sql", "upgrade_20261214_admin_reset_totp.sql")
	if upBytes, err := os.ReadFile(upgradePath); err == nil {
		if _, err := db.Exec("DELETE FROM db_sys_menus WHERE name = 'm_sysadmin:resettotp'"); err != nil {
			t.Fatalf("模拟升级前删除按钮失败: %v", err)
		}
		if _, err := db.Exec("UPDATE db_sys_role SET menuset = array_remove(menuset, 'm_sysadmin:resettotp')"); err != nil {
			t.Fatalf("模拟升级前清理角色权限失败: %v", err)
		}
		for round := 1; round <= 2; round++ {
			if _, err := db.Exec(string(upBytes)); err != nil {
				t.Fatalf("第 %d 次执行升级脚本失败: %v", round, err)
			}
		}
		var upMenuCount int
		if err := db.Get(&upMenuCount, "SELECT COUNT(*) FROM db_sys_menus WHERE name = 'm_sysadmin:resettotp' AND parent_id = 19 AND menu_class = 0 AND menu_type = 3 AND loged = true"); err != nil || upMenuCount != 1 {
			t.Fatalf("升级脚本执行后按钮行异常: count=%d err=%v", upMenuCount, err)
		}
		var upRoleCount int
		if err := db.Get(&upRoleCount, "SELECT COUNT(*) FROM db_sys_role WHERE parent_id = 1 AND code IN ('r_AdminSuper','r_AdminSystem') AND 'm_sysadmin:resettotp' = ANY(menuset)"); err != nil || upRoleCount != 2 {
			t.Fatalf("升级脚本执行后管理角色权限异常: count=%d err=%v", upRoleCount, err)
		}
		var badUserRoleCount int
		if err := db.Get(&badUserRoleCount, "SELECT COUNT(*) FROM db_sys_role WHERE parent_id = 2 AND 'm_sysadmin:resettotp' = ANY(menuset)"); err != nil || badUserRoleCount != 0 {
			t.Fatalf("升级脚本误污染用户角色权限: count=%d err=%v", badUserRoleCount, err)
		}
	}
}
