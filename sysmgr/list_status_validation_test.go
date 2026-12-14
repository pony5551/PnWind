// 文件职责：测试角色（SysRoleCont）、部门（SysDeptCont）、管理员（SysAdminCont）三个列表接口
// 搜索参数 status 的枚举校验，确保合法值正常查库、非法值在 pnctx.Bind 阶段即以 -20002 拦截且不触达数据库。
package sysmgr

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/validation"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"
)

// listQueryCall 记录模拟数据库捕获到的单条查询语句及其绑定参数。
type listQueryCall struct {
	query string
	args  []driver.NamedValue
}

// listSQLState 隔离记录单次用例期间的所有 SQL 查询调用，支持并发安全读取。
type listSQLState struct {
	mu    sync.Mutex
	calls []listQueryCall
}

func (s *listSQLState) record(query string, args []driver.NamedValue) {
	copied := make([]driver.NamedValue, len(args))
	copy(copied, args)
	s.mu.Lock()
	s.calls = append(s.calls, listQueryCall{query: query, args: copied})
	s.mu.Unlock()
}

func (s *listSQLState) snapshot() []listQueryCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]listQueryCall, len(s.calls))
	copy(out, s.calls)
	return out
}

type listSQLConnector struct{ state *listSQLState }

func (c *listSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &listSQLConn{state: c.state}, nil
}

func (c *listSQLConnector) Driver() driver.Driver { return listSQLDriver{} }

type listSQLDriver struct{}

func (listSQLDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unused: use sql.OpenDB with listSQLConnector")
}

type listSQLConn struct{ state *listSQLState }

func (c *listSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *listSQLConn) Close() error                        { return nil }
func (c *listSQLConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *listSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.record(query, args)
	if strings.Contains(query, "SELECT COUNT(*)") {
		return &listSQLRows{
			cols: []string{"count"},
			data: [][]driver.Value{{int64(0)}},
		}, nil
	}
	return &listSQLRows{cols: []string{"id"}}, nil
}

type listSQLRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *listSQLRows) Columns() []string { return r.cols }
func (r *listSQLRows) Close() error      { return nil }
func (r *listSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func openListValidationDB(t *testing.T) (*sqlx.DB, *listSQLState) {
	t.Helper()
	st := &listSQLState{}
	rawDB := sql.OpenDB(&listSQLConnector{state: st})
	t.Cleanup(func() { _ = rawDB.Close() })
	return sqlx.NewDb(rawDB, "postgres"), st
}

// callListEndpoint 通过真实 Fiber 路由与 utils.ErrorHandler 触发目标列表处理器，返回解码后的统一响应。
func callListEndpoint(
	t *testing.T,
	db *sqlx.DB,
	handler func(*pncontext.PnContext) error,
	body string,
) pncontext.Resp {
	t.Helper()
	app := fiber.New(fiber.Config{ErrorHandler: utils.ErrorHandler})
	app.Post("/list", func(ctx fiber.Ctx) error {
		pnctx := &pncontext.PnContext{
			Ctx:       ctx,
			DB:        db,
			TokenList: superAdminToken(),
		}
		return handler(pnctx)
	})
	req, err := http.NewRequest(http.MethodPost, "/list", bytes.NewBufferString(body))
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
	return out
}

// TestSearchParamsStatusValidation 验证三个搜索参数结构体在 validation.Bind 层的 status 枚举校验。
func TestSearchParamsStatusValidation(t *testing.T) {
	targets := []struct {
		name  string
		alloc func() any
	}{
		{name: "SysRoleSearchParams", alloc: func() any { return &models.SysRoleSearchParams{} }},
		{name: "SysDeptSearchParams", alloc: func() any { return &models.SysDeptSearchParams{} }},
		{name: "SysAdminSearchParams", alloc: func() any { return &models.SysAdminSearchParams{} }},
	}

	validBodies := []struct {
		name string
		body string
	}{
		{name: "空请求体", body: ``},
		{name: "未传status", body: `{}`},
		{name: "status为空串", body: `{"status":""}`},
		{name: "status为null", body: `{"status":null}`},
		{name: "status为0", body: `{"status":"0"}`},
		{name: "status为1", body: `{"status":"1"}`},
	}

	invalidBodies := []struct {
		name    string
		body    string
		wantMsg string
	}{
		{name: "非数字字符串", body: `{"status":"bad"}`, wantMsg: "状态必须是以下值之一：0、1"},
		{name: "越界枚举2", body: `{"status":"2"}`, wantMsg: "状态必须是以下值之一：0、1"},
		{name: "负数枚举-1", body: `{"status":"-1"}`, wantMsg: "状态必须是以下值之一：0、1"},
		{name: "SQL注入载荷", body: `{"status":"' OR 1=1--"}`, wantMsg: "状态必须是以下值之一：0、1"},
		{name: "含空白字符", body: `{"status":" 1 "}`, wantMsg: "状态必须是以下值之一：0、1"},
		{name: "非字符串数字类型", body: `{"status":1}`, wantMsg: "状态的格式不对"},
	}

	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			for _, tc := range validBodies {
				t.Run("合法_"+tc.name, func(t *testing.T) {
					if err := validation.Bind([]byte(tc.body), target.alloc()); err != nil {
						t.Fatalf("合法载荷 %s 不应报错: %v", tc.body, err)
					}
				})
			}
			for _, tc := range invalidBodies {
				t.Run("非法_"+tc.name, func(t *testing.T) {
					err := validation.Bind([]byte(tc.body), target.alloc())
					if err == nil {
						t.Fatalf("非法载荷 %s 应当校验失败", tc.body)
					}
					var validErr *validation.Error
					if !errors.As(err, &validErr) {
						t.Fatalf("非法载荷 %s 期望 *validation.Error，实际 %T: %v", tc.body, err, err)
					}
					if validErr.Error() != tc.wantMsg {
						t.Fatalf("非法载荷 %s 期望提示 %q，实际 %q", tc.body, tc.wantMsg, validErr.Error())
					}
				})
			}
		})
	}
}

// TestListControllersStatusGuard 验证角色、部门、管理员三个 Page_list 处理器：
//   - 传 ""、"0"、"1" 时通过校验并正常查询数据库（仅 "0"/"1" 拼接 status 过滤条件）；
//   - 传 "bad"、"2"、"' OR 1=1--" 等非法值时在 pnctx.Bind 阶段以 -20002 直接拒绝，零数据库查询。
func TestListControllersStatusGuard(t *testing.T) {
	roleCont := &SysRoleCont{}
	deptCont := &SysDeptCont{}
	adminCont := &SysAdminCont{}

	endpoints := []struct {
		name    string
		handler func(*pncontext.PnContext) error
	}{
		{name: "sysrole_list", handler: roleCont.Page_list},
		{name: "sysdept_list", handler: deptCont.Page_list},
		{name: "sysadmin_list", handler: adminCont.Page_list},
	}

	validCases := []struct {
		name       string
		body       string
		wantFilter string // 空串表示不应拼接 status= 条件
	}{
		{name: "空串查全部", body: `{"status":""}`, wantFilter: ""},
		{name: "停用0", body: `{"status":"0"}`, wantFilter: "0"},
		{name: "启用1", body: `{"status":"1"}`, wantFilter: "1"},
	}

	invalidCases := []struct {
		name string
		body string
	}{
		{name: "非数字bad", body: `{"status":"bad"}`},
		{name: "越界值2", body: `{"status":"2"}`},
		{name: "SQL注入载荷", body: `{"status":"' OR 1=1--"}`},
		{name: "数字类型误传", body: `{"status":1}`},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			for _, tc := range validCases {
				t.Run("放行_"+tc.name, func(t *testing.T) {
					db, st := openListValidationDB(t)
					res := callListEndpoint(t, db, ep.handler, tc.body)
					if res.Code != 0 {
						t.Fatalf("合法请求 %s 期望 code=0，实际 code=%d msg=%q", tc.body, res.Code, res.Message)
					}
					calls := st.snapshot()
					if len(calls) == 0 {
						t.Fatalf("合法请求 %s 应当执行数据库查询", tc.body)
					}
					hasStatusFilter := false
					hasStatusArg := false
					for _, c := range calls {
						if strings.Contains(c.query, "AND status=") {
							hasStatusFilter = true
						}
						for _, arg := range c.args {
							if s, ok := arg.Value.(string); ok && s == tc.wantFilter {
								hasStatusArg = true
							}
						}
					}
					if tc.wantFilter == "" && hasStatusFilter {
						t.Fatalf("status 为空串时不应拼接 AND status= 条件: %+v", calls)
					}
					if tc.wantFilter != "" && (!hasStatusFilter || !hasStatusArg) {
						t.Fatalf("status=%q 时应拼接 AND status= 并绑定对应参数: %+v", tc.wantFilter, calls)
					}
				})
			}

			for _, tc := range invalidCases {
				t.Run("拦截_"+tc.name, func(t *testing.T) {
					db, st := openListValidationDB(t)
					res := callListEndpoint(t, db, ep.handler, tc.body)
					if res.Code != utils.Resp_code_paramParsel20002 {
						t.Fatalf("非法请求 %s 期望 code=%d，实际 code=%d msg=%q",
							tc.body, utils.Resp_code_paramParsel20002, res.Code, res.Message)
					}
					if !strings.Contains(res.Message, "状态") {
						t.Fatalf("非法请求 %s 提示信息应包含字段中文名\"状态\"，实际 %q", tc.body, res.Message)
					}
					if calls := st.snapshot(); len(calls) != 0 {
						t.Fatalf("非法请求 %s 不应触发任何数据库查询，实际执行 %d 次: %+v", tc.body, len(calls), calls)
					}
				})
			}
		})
	}
}
