// 文件职责：测试系统管理 5 个控制器共 6 处物理删除/清空入口在 OpenDataDelete 开关下的门禁行为，
// 验证 OpenDataDelete=false 时仅真实超级管理员（user_type=1 且 user_id="superadmin"）豁免限制，
// 普通管理员、普通用户通道同名 "superadmin" 与匿名请求均严格返回 -90001 且零数据库调用。
package sysmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/pnlibs"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// delSQLState 并发安全记录单次用例期间触发的所有 SQL 语句。
type delSQLState struct {
	mu      sync.Mutex
	queries []string
}

func (s *delSQLState) record(query string) {
	s.mu.Lock()
	s.queries = append(s.queries, query)
	s.mu.Unlock()
}

func (s *delSQLState) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.queries))
	copy(out, s.queries)
	return out
}

func openDeleteGuardDB(t *testing.T) (database.DB, *delSQLState) {
	t.Helper()
	st := &delSQLState{}
	db := &mockPgxDB{
		execFn: func(_ context.Context, query string, _ ...any) (pgconn.CommandTag, error) {
			st.record(query)
			return pgconn.NewCommandTag("OK 1"), nil
		},
		queryFn: func(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
			st.record(query)
			if strings.Contains(query, "SELECT EXISTS(") {
				return newMockRows([]string{"exists"}, []any{false}), nil
			}
			return newMockRows([]string{"id"}), nil
		},
	}
	return db, st
}

// callDeleteEndpoint 经真实 Fiber 路由与 utils.ErrorHandler 调用删除/清空控制器方法。
func callDeleteEndpoint(
	t *testing.T,
	db database.DB,
	tok *models.SysTokenList,
	handler func(*pncontext.PnContext) error,
	body string,
) pncontext.Resp {
	t.Helper()
	app := fiber.New(fiber.Config{ErrorHandler: utils.ErrorHandler})
	app.Post("/del", func(ctx fiber.Ctx) error {
		pnctx := &pncontext.PnContext{
			Ctx: ctx,
			DB:  db,
		}
		if tok != nil {
			pnctx.TokenList = tok
		}
		return handler(pnctx)
	})
	req, err := http.NewRequest(http.MethodPost, "/del", bytes.NewBufferString(body))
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

// TestOpenDataDeleteSuperAdminExemption 覆盖 5 个系统管理控制器共 6 处删除/清空入口在 OpenDataDelete 开关下的全量门禁场景。
func TestOpenDataDeleteSuperAdminExemption(t *testing.T) {
	origOpen := core.GConfig.OpenDataDelete
	origCache := core.GConfig.SysConfigCache
	core.GConfig.SysConfigCache = pnlibs.NewPnObjects[string, string](pnlibs.NewStringHash())
	t.Cleanup(func() {
		core.GConfig.OpenDataDelete = origOpen
		core.GConfig.SysConfigCache = origCache
	})

	configsCont := &SysConfigsCont{}
	deptCont := &SysDeptCont{}
	logOptCont := &SysLogOptCont{}
	menusCont := &SysMenusCont{}
	roleCont := &SysRoleCont{}

	normalAdmin := &models.SysTokenList{
		UserType: models.UserTypeAdmin,
		UserId:   "admin01",
		Roles:    []string{"r_AdminSystem"},
	}
	forgedUserSuperAdmin := &models.SysTokenList{
		UserType: models.UserTypeUser,
		UserId:   utils.SuperAdminUserID,
		Roles:    []string{"r_UserBasic"},
	}
	realSuperAdmin := &models.SysTokenList{
		UserType: models.UserTypeAdmin,
		UserId:   utils.SuperAdminUserID,
		Roles:    []string{utils.SuperAdminRoleCode},
	}

	endpoints := []struct {
		name      string
		handler   func(*pncontext.PnContext) error
		hasBind   bool   // 是否有 DataIdsForm 参数绑定校验
		superOnly bool   // 接口自身是否额外要求仅限超级管理员
		validBody string // 合法业务请求体
		expectSQL string // 放行进入服务层后预期执行的删除/清空 SQL 特征片段
	}{
		{
			name:      "sysconfigs_del",
			handler:   configsCont.Page_del,
			hasBind:   true,
			superOnly: false,
			validBody: `{"ids":[101]}`,
			expectSQL: "DELETE FROM db_sys_config",
		},
		{
			name:      "sysdept_del",
			handler:   deptCont.Page_del,
			hasBind:   true,
			superOnly: false,
			validBody: `{"ids":[101]}`,
			expectSQL: "DELETE FROM db_sys_dept",
		},
		{
			name:      "syslogopt_del",
			handler:   logOptCont.Page_del,
			hasBind:   true,
			superOnly: true,
			validBody: `{"ids":[101]}`,
			expectSQL: "DELETE FROM db_sys_logopt",
		},
		{
			name:      "syslogopt_clear",
			handler:   logOptCont.Page_clear,
			hasBind:   false,
			superOnly: true,
			validBody: `{}`,
			expectSQL: `TRUNCATE TABLE "db_sys_logopt"`,
		},
		{
			name:      "sysmenus_del",
			handler:   menusCont.Page_del,
			hasBind:   true,
			superOnly: false,
			validBody: `{"ids":[101]}`,
			expectSQL: "delete from db_sys_menus",
		},
		{
			name:      "sysrole_del",
			handler:   roleCont.Page_del,
			hasBind:   true,
			superOnly: true,
			validBody: `{"ids":[101]}`,
			expectSQL: "delete from db_sys_role",
		},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			t.Run("disabled_blocks_normal_admin", func(t *testing.T) {
				core.GConfig.OpenDataDelete = false
				db, st := openDeleteGuardDB(t)
				got := callDeleteEndpoint(t, db, normalAdmin, ep.handler, ep.validBody)
				if got.Code != utils.Resp_code_OptFail90001 {
					t.Fatalf("OpenDataDelete=false 时普通管理员期望 %d，实际 %d (%s)",
						utils.Resp_code_OptFail90001, got.Code, got.Message)
				}
				if calls := st.snapshot(); len(calls) != 0 {
					t.Fatalf("被删除开关拦截时不应触发任何 SQL，实际 %v", calls)
				}
			})

			t.Run("disabled_blocks_normal_user_named_superadmin", func(t *testing.T) {
				core.GConfig.OpenDataDelete = false
				db, st := openDeleteGuardDB(t)
				got := callDeleteEndpoint(t, db, forgedUserSuperAdmin, ep.handler, ep.validBody)
				if got.Code != utils.Resp_code_OptFail90001 {
					t.Fatalf("OpenDataDelete=false 时普通用户通道同名 superadmin 期望 %d，实际 %d (%s)",
						utils.Resp_code_OptFail90001, got.Code, got.Message)
				}
				if calls := st.snapshot(); len(calls) != 0 {
					t.Fatalf("普通用户通道伪造 superadmin 不应触发任何 SQL，实际 %v", calls)
				}
			})

			t.Run("disabled_blocks_nil_token", func(t *testing.T) {
				core.GConfig.OpenDataDelete = false
				db, st := openDeleteGuardDB(t)
				got := callDeleteEndpoint(t, db, nil, ep.handler, ep.validBody)
				if got.Code != utils.Resp_code_OptFail90001 {
					t.Fatalf("OpenDataDelete=false 时无令牌请求期望 %d，实际 %d (%s)",
						utils.Resp_code_OptFail90001, got.Code, got.Message)
				}
				if calls := st.snapshot(); len(calls) != 0 {
					t.Fatalf("无令牌请求不应触发任何 SQL，实际 %v", calls)
				}
			})

			if ep.hasBind {
				t.Run("disabled_allows_real_superadmin_into_bind", func(t *testing.T) {
					core.GConfig.OpenDataDelete = false
					db, st := openDeleteGuardDB(t)
					got := callDeleteEndpoint(t, db, realSuperAdmin, ep.handler, `{}`)
					if got.Code == utils.Resp_code_OptFail90001 {
						t.Fatalf("OpenDataDelete=false 时超级管理员不应返回 %d (%s)", got.Code, got.Message)
					}
					if got.Code != utils.Resp_code_paramParsel20002 {
						t.Fatalf("超级管理员传空对象应越过开关进入参数校验返回 %d，实际 %d (%s)",
							utils.Resp_code_paramParsel20002, got.Code, got.Message)
					}
					if calls := st.snapshot(); len(calls) != 0 {
						t.Fatalf("参数校验失败时不应执行 SQL，实际 %v", calls)
					}
				})
			}

			t.Run("disabled_allows_real_superadmin_to_execute", func(t *testing.T) {
				core.GConfig.OpenDataDelete = false
				db, st := openDeleteGuardDB(t)
				got := callDeleteEndpoint(t, db, realSuperAdmin, ep.handler, ep.validBody)
				if got.Code != 0 {
					t.Fatalf("OpenDataDelete=false 时超级管理员执行有效请求期望 code=0，实际 %d (%s)",
						got.Code, got.Message)
				}
				calls := st.snapshot()
				matched := false
				for _, q := range calls {
					if strings.Contains(q, ep.expectSQL) {
						matched = true
						break
					}
				}
				if !matched {
					t.Fatalf("超级管理员放行后应执行包含 %q 的 SQL，实际执行: %v", ep.expectSQL, calls)
				}
			})

			t.Run("enabled_allows_normal_admin", func(t *testing.T) {
				core.GConfig.OpenDataDelete = true
				db, st := openDeleteGuardDB(t)
				got := callDeleteEndpoint(t, db, normalAdmin, ep.handler, `{}`)
				if got.Code == utils.Resp_code_OptFail90001 {
					t.Fatalf("OpenDataDelete=true 时普通管理员不应被删除开关拦截，实际 %d (%s)",
						got.Code, got.Message)
				}
				if ep.superOnly {
					if got.Code != utils.Resp_code_authFail30002 {
						t.Fatalf("仅限超级管理员接口在 OpenDataDelete=true 时普通管理员应返回 %d，实际 %d (%s)",
							utils.Resp_code_authFail30002, got.Code, got.Message)
					}
				} else {
					if got.Code != utils.Resp_code_paramParsel20002 {
						t.Fatalf("OpenDataDelete=true 时普通管理员应越过开关进入参数校验返回 %d，实际 %d (%s)",
							utils.Resp_code_paramParsel20002, got.Code, got.Message)
					}
				}
				if calls := st.snapshot(); len(calls) != 0 {
					t.Fatalf("预期在参数校验或超管权限守卫处结束，不应触发 SQL，实际 %v", calls)
				}
			})

			if ep.superOnly {
				t.Run("enabled_blocks_forged_superadmin_on_super_only", func(t *testing.T) {
					core.GConfig.OpenDataDelete = true
					db, st := openDeleteGuardDB(t)
					got := callDeleteEndpoint(t, db, forgedUserSuperAdmin, ep.handler, ep.validBody)
					if got.Code != utils.Resp_code_authFail30002 {
						t.Fatalf("OpenDataDelete=true 时普通用户同名 superadmin 调仅超管接口期望 %d，实际 %d (%s)",
							utils.Resp_code_authFail30002, got.Code, got.Message)
					}
					if calls := st.snapshot(); len(calls) != 0 {
						t.Fatalf("普通用户同名 superadmin 不应触发任何 SQL，实际 %v", calls)
					}
				})
			}
		})
	}
}
