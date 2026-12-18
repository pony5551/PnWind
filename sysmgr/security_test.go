package sysmgr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/validation"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

// TestValidateAvatar 验证头像安全白名单拦截 SVG、JavaScript、路径穿越与超长数据，放行合法位图与站内图片。
func TestValidateAvatar(t *testing.T) {
	valid := []string{
		"",
		"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
		"data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/",
		"/static/avatar/default.png",
		"/assets/img/u_1.webp",
	}
	for _, v := range valid {
		if err := utils.ValidateAvatar(v); err != nil {
			t.Errorf("合法头像 %q 不应报错: %v", v, err)
		}
	}

	blocked := []string{
		"data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+PC9zdmc+",
		"data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==",
		"javascript:alert(1)",
		"https://evil.example.com/tracker.png",
		"/static/../../etc/passwd.png",
		"/uploads/evil.svg",
		"data:image/png;base64," + strings.Repeat("A", utils.MaxAvatarLength+10),
	}
	for _, bad := range blocked {
		if err := utils.ValidateAvatar(bad); err == nil {
			t.Errorf("危险头像 %q 应当被 ValidateAvatar 拒绝", bad)
		}
	}
}

// TestFixAuthsAndMenuFrameSrcValidation 验证按钮 auths 严格 JSON 字符串校验与 FrameSrc 阻断 javascript: 协议。
func TestFixAuthsAndMenuFrameSrcValidation(t *testing.T) {
	// 按钮类型（MenuType=3）合法 JSON 字符串
	f1 := models.MenusForm{MenuType: 3, Auths: []byte(`"m_sysdept:add"`)}
	if err := fixAuths(&f1); err != nil {
		t.Fatalf("合法按钮 auths 不应报错: %v", err)
	}
	if f1.Name != "m_sysdept:add" || string(f1.Auths) != `"m_sysdept:add"` {
		t.Fatalf("fixAuths 规范化结果异常: name=%q auths=%s", f1.Name, string(f1.Auths))
	}

	// 按钮传入 JSON 数组或对象必须拒绝
	for _, raw := range []string{`["m_sysdept:add"]`, `{"k":"v"}`, `""`, `null`} {
		f := models.MenusForm{MenuType: 3, Auths: []byte(raw)}
		if err := fixAuths(&f); err == nil {
			t.Errorf("非法按钮 auths=%s 应当被 fixAuths 拒绝", raw)
		}
	}

	// 菜单 FrameSrc 必须拒绝 javascript:/data: 等协议，允许空串与 http/https
	var badMenu models.MenusForm
	err := validation.Bind([]byte(`{"menuType":1,"title":"测试","name":"m_test","path":"/test","frameSrc":"javascript:alert(1)"}`), &badMenu)
	if err == nil {
		t.Fatal("MenusForm.FrameSrc 应当拒绝 javascript: 协议")
	}

	var goodMenu models.MenusForm
	err = validation.Bind([]byte(`{"menuType":1,"title":"测试","name":"m_test","path":"/test","frameSrc":"https://docs.example.com/guide"}`), &goodMenu)
	if err != nil {
		t.Fatalf("合法 https FrameSrc 不应校验失败: %v", err)
	}

	// Tab菜单（MenuType=4）校验：menuType=4 放行，menuType=5 拒绝，menuType=4 时 name/path 必填
	var tabMenu models.MenusForm
	if err := validation.Bind([]byte(`{"menuType":4,"parentId":10,"title":"机主代理","name":"m_owner_agent","path":"/sysmgr/rental/owner/index"}`), &tabMenu); err != nil {
		t.Fatalf("合法 Tab菜单（menuType=4）不应校验失败: %v", err)
	}
	var badType models.MenusForm
	if err := validation.Bind([]byte(`{"menuType":5,"parentId":10,"title":"非法类型","name":"m_bad","path":"/bad"}`), &badType); err == nil {
		t.Fatal("MenusForm.MenuType=5 应当被 oneof 校验拒绝")
	}
	var missingName models.MenusForm
	if err := validation.Bind([]byte(`{"menuType":4,"parentId":10,"title":"缺路由名","path":"/tab/a"}`), &missingName); err == nil {
		t.Fatal("Tab菜单缺少 name 时应当被拒绝")
	}
	var missingPath models.MenusForm
	if err := validation.Bind([]byte(`{"menuType":4,"parentId":10,"title":"缺路由路径","name":"m_tab_a"}`), &missingPath); err == nil {
		t.Fatal("Tab菜单缺少 path 时应当被拒绝")
	}
}

// TestSysConfigsSecurityGuards 验证公开系统配置分组白名单与禁止新增 sys 分组配置。
func TestSysConfigsSecurityGuards(t *testing.T) {
	if !isPublicSysConfigKey("sys.siteName") || !isPublicSysConfigKey("web.pageSize") {
		t.Fatal("sys.* 与 web.* 应当在公开配置白名单内")
	}
	for _, priv := range []string{"smtp.password", "oss.secretKey", "internal.token", "secret.key"} {
		if isPublicSysConfigKey(priv) {
			t.Errorf("非公开配置键 %q 不应被 getsysconfig 返回", priv)
		}
	}

	// Insert 拒绝写入受保护的 sys 分组（在落库前即拦截）
	svc := &SysConfigsService{}
	err := svc.Insert(nil, &models.SysConfigAddForm{Sort: "sys", Key: "evil", Value: "1"})
	if err == nil || !strings.Contains(err.Error(), "不允许新增") {
		t.Fatalf("Insert 应当拒绝写入 sys 分组，实际 err=%v", err)
	}
}

// TestAdminStrongTypedFormBinding 验证管理员强类型表单拒绝漏传 status、越权状态值，并兼容基础设置页大分页软截断。
func TestAdminStrongTypedFormBinding(t *testing.T) {
	var sw models.SysAdminSwitchForm
	if err := validation.Bind([]byte(`{"id":1}`), &sw); err == nil {
		t.Fatal("SysAdminSwitchForm 漏传 status 时必须报错（防止默认 0 误停用）")
	}
	if err := validation.Bind([]byte(`{"id":1,"status":99}`), &sw); err == nil {
		t.Fatal("SysAdminSwitchForm 应当拒绝非法状态值 99")
	}
	if err := validation.Bind([]byte(`{"id":1,"status":0}`), &sw); err != nil || sw.Status == nil || *sw.Status != 0 {
		t.Fatalf("合法停用状态值 0 不应失败: err=%v status=%v", err, sw.Status)
	}
	if err := validation.Bind([]byte(`{"id":1,"status":1}`), &sw); err != nil || sw.Status == nil || *sw.Status != 1 {
		t.Fatalf("合法启用状态值 1 不应失败: err=%v status=%v", err, sw.Status)
	}

	var addForm models.SysAdminForm
	// gender 支持前端 -1（未设置）、0、1、2；remark 可选且上限 2000 字符
	if err := validation.Bind([]byte(`{"username":"测试","gender":-1,"status":1,"remark":"值班运维管理员"}`), &addForm); err != nil {
		t.Fatalf("合法 SysAdminForm（gender=-1, remark）不应失败: %v", err)
	}
	if addForm.Remark != "值班运维管理员" {
		t.Fatalf("SysAdminForm.Remark 绑定值异常: %q", addForm.Remark)
	}
	if err := validation.Bind([]byte(`{"username":"测试","gender":-1,"status":1,"remark":"`+strings.Repeat("a", 2001)+`"}`), &addForm); err == nil {
		t.Fatal("超长 remark（>2000）应当被拒绝")
	}
	if err := validation.Bind([]byte(`{"username":"测试","gender":9,"status":1}`), &addForm); err == nil {
		t.Fatal("非法 gender=9 应当被拒绝")
	}

	// 基础设置页固定传 pageSize: 5000，Bind 须放行并由 Normalize 软截断至 MaxPageSize=1000
	var cfgParams models.SysConfigSearchParams
	if err := validation.Bind([]byte(`{"sort":"","pageSize":5000,"currentPage":1}`), &cfgParams); err != nil {
		t.Fatalf("SysConfigSearchParams 不应硬拒绝 pageSize=5000: %v", err)
	}
	limit, offset := cfgParams.Normalize(100)
	if limit != models.MaxPageSize || offset != 0 {
		t.Fatalf("Normalize 应将 5000 软截断为 %d，实际 limit=%d offset=%d", models.MaxPageSize, limit, offset)
	}
}

// -------------------------------------------------------------------------
// REQ-07 单测：令牌强踢保护、受信浏览器联动清理、部门 DataScope 与防孤儿校验
// -------------------------------------------------------------------------

type mockTokenKickQuerier struct {
	callerDeptID int64
	allowedDepts []int64
	tokens       []struct {
		UserType int16  `db:"user_type"`
		UserId   string `db:"user_id"`
	}
	admins []struct {
		Id     int64  `db:"id"`
		UserId string `db:"user_id"`
		DeptId int64  `db:"dept_id"`
	}
	adminRoles map[int64]database.StringArray
	roleMenus  map[string]database.StringArray
}

func (m *mockTokenKickQuerier) GetContext(_ context.Context, dest any, query string, _ ...any) error {
	if strings.Contains(query, "SELECT dept_id FROM db_sys_admin") {
		*(dest.(*int64)) = m.callerDeptID
		return nil
	}
	return sql.ErrNoRows
}

func (m *mockTokenKickQuerier) SelectContext(_ context.Context, dest any, query string, _ ...any) error {
	switch {
	case strings.Contains(query, "FROM db_sys_tokenlist"):
		dv := reflect.ValueOf(dest).Elem()
		for _, tok := range m.tokens {
			elem := reflect.New(dv.Type().Elem()).Elem()
			elem.FieldByName("UserType").SetInt(int64(tok.UserType))
			elem.FieldByName("UserId").SetString(tok.UserId)
			dv.Set(reflect.Append(dv, elem))
		}
		return nil
	case strings.Contains(query, "WITH RECURSIVE sub"):
		*(dest.(*[]int64)) = append([]int64(nil), m.allowedDepts...)
		return nil
	case strings.Contains(query, "SELECT id, user_id, dept_id FROM db_sys_admin"):
		dv := reflect.ValueOf(dest).Elem()
		for _, a := range m.admins {
			elem := reflect.New(dv.Type().Elem()).Elem()
			elem.FieldByName("Id").SetInt(a.Id)
			elem.FieldByName("UserId").SetString(a.UserId)
			elem.FieldByName("DeptId").SetInt(a.DeptId)
			dv.Set(reflect.Append(dv, elem))
		}
		return nil
	case strings.Contains(query, "SELECT user_id, roles FROM db_sys_admin"):
		dv := reflect.ValueOf(dest).Elem()
		for _, a := range m.admins {
			elem := reflect.New(dv.Type().Elem()).Elem()
			elem.FieldByName("UserId").SetString(a.UserId)
			elem.FieldByName("Roles").Set(reflect.ValueOf(m.adminRoles[a.Id]))
			dv.Set(reflect.Append(dv, elem))
		}
		return nil
	case strings.Contains(query, "SELECT menuset FROM db_sys_role"):
		out := dest.(*[]database.StringArray)
		for _, ms := range m.roleMenus {
			*out = append(*out, ms)
		}
		return nil
	}
	return nil
}

// TestTokenKickProtectionAndDataScope 验证 REQ-07 验收条件：
// 非超管不得强踢 superadmin、不得强踢高权限管理员、不得强踢超出自身部门范围的管理员；
// 同范围内低/平权管理员及普通用户令牌允许强踢，超管全放行。
func TestTokenKickProtectionAndDataScope(t *testing.T) {
	subAdminCtx := &pncontext.PnContext{
		TokenList: &models.SysTokenList{
			UserType:    models.UserTypeAdmin,
			UserId:      "u_mgr",
			Roles:       database.StringArray{"r_SubMgr"},
			UserMenuSet: database.StringArray{"m_systokenlist:del", "m_sysdept:list"},
		},
	}
	superCtx := &pncontext.PnContext{
		TokenList: &models.SysTokenList{
			UserType: models.UserTypeAdmin,
			UserId:   utils.SuperAdminUserID,
			Roles:    database.StringArray{utils.SuperAdminRoleCode},
		},
	}

	// 1. 非超管尝试强踢 superadmin 必须返回 -30002
	qSuperTarget := &mockTokenKickQuerier{
		callerDeptID: 10,
		allowedDepts: []int64{10, 11},
		tokens: []struct {
			UserType int16  `db:"user_type"`
			UserId   string `db:"user_id"`
		}{{UserType: models.UserTypeAdmin, UserId: utils.SuperAdminUserID}},
	}
	err := validateTokenKickTargets(context.Background(), qSuperTarget, subAdminCtx, []int64{1})
	var bizErr *pncontext.Error
	if !errors.As(err, &bizErr) || bizErr.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("非超管强踢 superadmin 必须返回 -30002，实际 err=%v", err)
	}
	// 超管可强踢任意会话
	if err := validateTokenKickTargets(context.Background(), qSuperTarget, superCtx, []int64{1}); err != nil {
		t.Fatalf("superadmin 应允许强踢会话，实际 err=%v", err)
	}

	// 2. 非超管强踢跨部门管理员必须返回 -30002
	qCrossDept := &mockTokenKickQuerier{
		callerDeptID: 10,
		allowedDepts: []int64{10, 11},
		tokens: []struct {
			UserType int16  `db:"user_type"`
			UserId   string `db:"user_id"`
		}{{UserType: models.UserTypeAdmin, UserId: "u_other_dept"}},
		admins: []struct {
			Id     int64  `db:"id"`
			UserId string `db:"user_id"`
			DeptId int64  `db:"dept_id"`
		}{{Id: 22, UserId: "u_other_dept", DeptId: 99}},
		adminRoles: map[int64]database.StringArray{22: {"r_Op"}},
		roleMenus:  map[string]database.StringArray{"r_Op": {"m_sysdept:list"}},
	}
	err = validateTokenKickTargets(context.Background(), qCrossDept, subAdminCtx, []int64{2})
	if !errors.As(err, &bizErr) || bizErr.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("非超管强踢跨部门管理员必须返回 -30002，实际 err=%v", err)
	}

	// 3. 非超管强踢同部门高权限管理员必须返回 -30002
	qHigherPerm := &mockTokenKickQuerier{
		callerDeptID: 10,
		allowedDepts: []int64{10, 11},
		tokens: []struct {
			UserType int16  `db:"user_type"`
			UserId   string `db:"user_id"`
		}{{UserType: models.UserTypeAdmin, UserId: "u_boss"}},
		admins: []struct {
			Id     int64  `db:"id"`
			UserId string `db:"user_id"`
			DeptId int64  `db:"dept_id"`
		}{{Id: 33, UserId: "u_boss", DeptId: 10}},
		adminRoles: map[int64]database.StringArray{33: {"r_Boss"}},
		roleMenus:  map[string]database.StringArray{"r_Boss": {"m_sysrole:del"}},
	}
	err = validateTokenKickTargets(context.Background(), qHigherPerm, subAdminCtx, []int64{3})
	if !errors.As(err, &bizErr) || bizErr.Code != utils.Resp_code_authFail30002 {
		t.Fatalf("非超管强踢高权限管理员必须返回 -30002，实际 err=%v", err)
	}

	// 4. 非超管强踢范围内同/低权管理员及普通用户令牌放行
	qAllowed := &mockTokenKickQuerier{
		callerDeptID: 10,
		allowedDepts: []int64{10, 11},
		tokens: []struct {
			UserType int16  `db:"user_type"`
			UserId   string `db:"user_id"`
		}{
			{UserType: models.UserTypeAdmin, UserId: "u_sub"},
			{UserType: models.UserTypeUser, UserId: "user_100"},
		},
		admins: []struct {
			Id     int64  `db:"id"`
			UserId string `db:"user_id"`
			DeptId int64  `db:"dept_id"`
		}{{Id: 44, UserId: "u_sub", DeptId: 11}},
		adminRoles: map[int64]database.StringArray{44: {"r_Op"}},
		roleMenus:  map[string]database.StringArray{"r_Op": {"m_sysdept:list"}},
	}
	if err := validateTokenKickTargets(context.Background(), qAllowed, subAdminCtx, []int64{4, 5}); err != nil {
		t.Fatalf("同范围内低权管理员与普通用户应允许强踢，实际 err=%v", err)
	}
}

// TestDeptUpdateScopeGuard 验证部门修改的 DataScope 边界校验（允许不改上级地编辑本部门，禁止越权改他人部门或挪出范围）。
func TestDeptUpdateScopeGuard(t *testing.T) {
	limited := &utils.DataScope{UserId: "u_mgr", DeptId: 10, AllowedDeptIDs: []int64{10, 11, 12}}
	if err := validateDeptUpdateScope(limited, 99, 1, 1); err == nil {
		t.Fatal("修改超出范围的部门 99 必须拒绝")
	}
	if err := validateDeptUpdateScope(limited, 10, 1, 1); err != nil {
		t.Fatalf("不改动 parent_id 仅修改自身根部门 10 信息应当放行，实际 err=%v", err)
	}
	if err := validateDeptUpdateScope(limited, 10, 1, 11); err == nil {
		t.Fatal("尝试迁移自身根部门 10 的上级必须拒绝")
	}
	if err := validateDeptUpdateScope(limited, 11, 10, 0); err == nil {
		t.Fatal("将子部门 11 迁移到范围外上级 0 必须拒绝")
	}
	if err := validateDeptUpdateScope(limited, 11, 10, 12); err != nil {
		t.Fatalf("在自身范围内迁移子部门 11 -> 12 应当放行，实际 err=%v", err)
	}
}

// ---- 轻量内存 SQL 驱动，用于无外部库时端到端验证事务内 db_sys_trusted 清理与防孤儿部门删除 ----

type recSQLState struct {
	mu                  sync.Mutex
	execQueries         []string
	execArgs            [][]driver.NamedValue
	hasChildren         bool
	hasAdmins           bool
	adminNoticeQueries  int
	adminNoticeArgs     [][]driver.NamedValue
	mustChangePwd       bool
	mustChangePwdNoRows bool
	mustChangePwdErr    error
}

type recSQLDriver struct {
	state *recSQLState
}

func (d *recSQLDriver) Open(_ string) (driver.Conn, error) { return &recSQLConn{state: d.state}, nil }

type recSQLConn struct{ state *recSQLState }

func (c *recSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *recSQLConn) Close() error                        { return nil }
func (c *recSQLConn) Begin() (driver.Tx, error)           { return &recSQLTx{}, nil }
func (c *recSQLConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &recSQLTx{}, nil
}

func (c *recSQLConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	c.state.execQueries = append(c.state.execQueries, query)
	c.state.execArgs = append(c.state.execArgs, append([]driver.NamedValue(nil), args...))
	c.state.mu.Unlock()
	return driver.RowsAffected(1), nil
}

func (c *recSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	hasChildren := c.state.hasChildren
	hasAdmins := c.state.hasAdmins
	c.state.mu.Unlock()

	switch {
	case strings.Contains(query, "SELECT must_change_pwd FROM db_sys_admin"):
		c.state.mu.Lock()
		c.state.adminNoticeQueries++
		c.state.adminNoticeArgs = append(c.state.adminNoticeArgs, append([]driver.NamedValue(nil), args...))
		qErr := c.state.mustChangePwdErr
		noRows := c.state.mustChangePwdNoRows
		val := c.state.mustChangePwd
		c.state.mu.Unlock()
		if qErr != nil {
			return nil, qErr
		}
		if noRows {
			return &recSQLRows{cols: []string{"must_change_pwd"}}, nil
		}
		return &recSQLRows{cols: []string{"must_change_pwd"}, data: [][]driver.Value{{val}}}, nil
	case strings.Contains(query, "from db_sys_menus"):
		var menuClass int64 = -1
		if len(args) > 0 {
			if v, ok := args[0].Value.(int64); ok {
				menuClass = v
			}
		}
		now := time.Now()
		cols := []string{
			"id", "menu_class", "menu_type", "parent_id", "title", "name", "path", "component",
			"rank", "redirect", "icon", "extra_icon", "enter_transition", "leave_transition",
			"active_path", "auths", "frame_src", "frame_loading", "keep_alive", "hidden_tag",
			"fixed_tag", "show_link", "show_parent", "loged", "created_at", "updated_at",
		}
		var rows [][]driver.Value
		if menuClass < 0 || menuClass == int64(models.MenuClassAdmin) {
			rows = append(rows, []driver.Value{
				int64(19), int64(models.MenuClassAdmin), int64(0), int64(0), "管理员管理", "m_sysadmin", "/sysmgr/sysset/sysadmin/index", "",
				int64(2), "", "ri:admin-line", "", "", "", "", []byte(`""`), "", true, true, false, false, true, false, false, now, now,
			})
		}
		if menuClass < 0 || menuClass == int64(models.MenuClassUser) {
			rows = append(rows, []driver.Value{
				int64(330), int64(models.MenuClassUser), int64(0), int64(0), "个人中心", "m_myprofile", "/sysuser/myprofile/index", "",
				int64(100), "", "ri:user-settings-line", "", "", "", "", []byte(`""`), "", true, true, false, false, true, false, false, now, now,
			})
		}
		return &recSQLRows{cols: cols, data: rows}, nil
	case strings.Contains(query, "SELECT user_id, roles FROM db_sys_admin"):
		return &recSQLRows{cols: []string{"user_id", "roles"}, data: [][]driver.Value{{"u_target", "{r_Op}"}}}, nil
	case strings.Contains(query, "DELETE FROM db_sys_tokenlist"):
		return &recSQLRows{cols: []string{"user_id"}, data: [][]driver.Value{{"u_target"}}}, nil
	case strings.Contains(query, "SELECT id FROM db_sys_dept WHERE id = ANY"):
		return &recSQLRows{cols: []string{"id"}, data: [][]driver.Value{{int64(10)}}}, nil
	case strings.Contains(query, "FROM db_sys_dept WHERE parent_id = ANY"):
		return &recSQLRows{cols: []string{"exists"}, data: [][]driver.Value{{hasChildren}}}, nil
	case strings.Contains(query, "FROM db_sys_admin WHERE deleted_at IS NULL AND dept_id = ANY"):
		return &recSQLRows{cols: []string{"exists"}, data: [][]driver.Value{{hasAdmins}}}, nil
	default:
		return &recSQLRows{cols: []string{"v"}}, nil
	}
}

type recSQLTx struct{}

func (*recSQLTx) Commit() error   { return nil }
func (*recSQLTx) Rollback() error { return nil }

type recSQLRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *recSQLRows) Columns() []string { return r.cols }
func (r *recSQLRows) Close() error      { return nil }
func (r *recSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

var (
	recDriverOnce  sync.Once
	recDriverState = &recSQLState{}
)

func openRecSQLDB(t *testing.T) (*sqlx.DB, *recSQLState) {
	t.Helper()
	recDriverOnce.Do(func() {
		sql.Register("pnwind_rec_sql_test", &recSQLDriver{state: recDriverState})
	})
	recDriverState.mu.Lock()
	recDriverState.execQueries = nil
	recDriverState.execArgs = nil
	recDriverState.hasChildren = false
	recDriverState.hasAdmins = false
	recDriverState.adminNoticeQueries = 0
	recDriverState.adminNoticeArgs = nil
	recDriverState.mustChangePwd = false
	recDriverState.mustChangePwdNoRows = false
	recDriverState.mustChangePwdErr = nil
	recDriverState.mu.Unlock()

	rawDB, err := sql.Open("pnwind_rec_sql_test", "")
	if err != nil {
		t.Fatalf("打开测试 SQL 驱动失败: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	return sqlx.NewDb(rawDB, "postgres"), recDriverState
}

func hasTrustedDelete(queries []string) bool {
	for _, q := range queries {
		if strings.Contains(q, "DELETE FROM db_sys_trusted") {
			return true
		}
	}
	return false
}

// TestSysAdminRevokesTrustedOnDeleteSwitchResetPwd 验证 REQ-07 验收条件：
// SysAdminService 执行 Delete、停用 SwitchState(state!=1) 及 ResetPwd(重置登录密码) 时，
// 均在同一事务内执行 DELETE FROM db_sys_trusted 清除目标管理员的受信浏览器记录。
func TestSysAdminRevokesTrustedOnDeleteSwitchResetPwd(t *testing.T) {
	db, st := openRecSQLDB(t)
	superCtx := &pncontext.PnContext{
		DB: db,
		TokenList: &models.SysTokenList{
			UserType: models.UserTypeAdmin,
			UserId:   utils.SuperAdminUserID,
			Roles:    database.StringArray{utils.SuperAdminRoleCode},
		},
	}
	svc := &SysAdminService{}

	// 1. Delete 必须清理 db_sys_trusted
	if err := svc.Delete(superCtx, []int64{42}); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if !hasTrustedDelete(st.execQueries) {
		t.Fatalf("Delete 未在同一事务内清理 db_sys_trusted，执行 SQL=%v", st.execQueries)
	}

	// 2. SwitchState 停用（state=0）必须清理 db_sys_trusted；启用（state=1）不清理
	st.execQueries = nil
	if err := svc.SwitchState(superCtx, 42, 0); err != nil {
		t.Fatalf("SwitchState(0) 失败: %v", err)
	}
	if !hasTrustedDelete(st.execQueries) {
		t.Fatalf("SwitchState(0) 未在同一事务内清理 db_sys_trusted，执行 SQL=%v", st.execQueries)
	}
	st.execQueries = nil
	if err := svc.SwitchState(superCtx, 42, 1); err != nil {
		t.Fatalf("SwitchState(1) 失败: %v", err)
	}
	if hasTrustedDelete(st.execQueries) {
		t.Fatalf("SwitchState(1) 启用时不应误删 db_sys_trusted")
	}

	// 3. ResetPwd 重置登录密码必须清理 db_sys_trusted
	st.execQueries = nil
	if err := svc.ResetPwd(superCtx, 42, "new-login-hash-32chars", ""); err != nil {
		t.Fatalf("ResetPwd 失败: %v", err)
	}
	if !hasTrustedDelete(st.execQueries) {
		t.Fatalf("ResetPwd 重置登录密码未在同一事务内清理 db_sys_trusted，执行 SQL=%v", st.execQueries)
	}
}

// TestSysDeptDeleteBlocksOrphans 验证 REQ-07：删除仍挂有下级部门或活跃管理员的部门必须被阻断，干净叶子部门允许删除。
func TestSysDeptDeleteBlocksOrphans(t *testing.T) {
	db, st := openRecSQLDB(t)
	superCtx := &pncontext.PnContext{
		DB: db,
		TokenList: &models.SysTokenList{
			UserType: models.UserTypeAdmin,
			UserId:   utils.SuperAdminUserID,
			Roles:    database.StringArray{utils.SuperAdminRoleCode},
		},
	}
	svc := &SysDeptService{}

	// 存在下级部门时拒绝删除
	st.hasChildren = true
	if err := svc.Delete(superCtx, []int64{10}); err == nil || !strings.Contains(err.Error(), "下级部门") {
		t.Fatalf("存在下级部门时应当拒绝删除，实际 err=%v", err)
	}

	// 存在活跃管理员时拒绝删除
	st.hasChildren = false
	st.hasAdmins = true
	if err := svc.Delete(superCtx, []int64{10}); err == nil || !strings.Contains(err.Error(), "管理员") {
		t.Fatalf("存在活跃管理员时应当拒绝删除，实际 err=%v", err)
	}

	// 无下级部门且无管理员时允许删除
	st.hasChildren = false
	st.hasAdmins = false
	st.execQueries = nil
	if err := svc.Delete(superCtx, []int64{10}); err != nil {
		t.Fatalf("无孤儿依赖的部门应当允许删除，实际 err=%v", err)
	}
	if len(st.execQueries) == 0 || !strings.Contains(st.execQueries[len(st.execQueries)-1], "DELETE FROM db_sys_dept") {
		t.Fatalf("未执行 DELETE FROM db_sys_dept: %v", st.execQueries)
	}
}

// TestSysAdminResetPwdMustChangePwd 验证 ResetPwd 对 must_change_pwd 的条件清理语义：
//   - 仅修改二次密码（newPwd 为空、newPwd2 非空）时，参数 $1 传空串，SQL CASE 分支保留原 must_change_pwd 且不删受信浏览器；
//   - 修改登录密码（newPwd 非空）时，参数 $1 传 bcrypt 摘要，SQL CASE 分支将 must_change_pwd 置为 false 并清理受信浏览器。
func TestSysAdminResetPwdMustChangePwd(t *testing.T) {
	db, st := openRecSQLDB(t)
	superCtx := &pncontext.PnContext{
		DB: db,
		TokenList: &models.SysTokenList{
			UserType: models.UserTypeAdmin,
			UserId:   utils.SuperAdminUserID,
			Roles:    database.StringArray{utils.SuperAdminRoleCode},
		},
	}
	svc := &SysAdminService{}

	findAdminUpdate := func() (string, []driver.NamedValue) {
		for i, q := range st.execQueries {
			if strings.Contains(q, "UPDATE db_sys_admin") {
				return q, st.execArgs[i]
			}
		}
		t.Fatalf("未捕获到 UPDATE db_sys_admin 语句，已执行 SQL=%v", st.execQueries)
		return "", nil
	}

	// 1. 仅修改二次密码：不得清除 must_change_pwd，也不清理 db_sys_trusted
	if err := svc.ResetPwd(superCtx, 1, "", "secondary-pwd-32chars-xxxxxxxxxx"); err != nil {
		t.Fatalf("仅改二次密码失败: %v", err)
	}
	q1, args1 := findAdminUpdate()
	if !strings.Contains(q1, "must_change_pwd = CASE WHEN $1 <> '' THEN false ELSE must_change_pwd END") {
		t.Fatalf("UPDATE db_sys_admin 缺少 must_change_pwd 条件清理子句: %s", q1)
	}
	if len(args1) != 3 {
		t.Fatalf("期望 3 个绑定参数，实际 %d", len(args1))
	}
	if s1, ok := args1[0].Value.(string); !ok || s1 != "" {
		t.Fatalf("仅改二次密码时 $1 应为空串以保留 must_change_pwd，实际 %#v", args1[0].Value)
	}
	if s2, ok := args1[1].Value.(string); !ok || !utils.IsBcryptHash(s2) {
		t.Fatalf("仅改二次密码时 $2 应为 bcrypt 摘要，实际 %#v", args1[1].Value)
	}
	if idArg, ok := args1[2].Value.(int64); !ok || idArg != 1 {
		t.Fatalf("目标 id 参数异常: %#v", args1[2].Value)
	}
	if hasTrustedDelete(st.execQueries) {
		t.Fatalf("仅改二次密码不应误删 db_sys_trusted")
	}

	// 2. 修改登录密码：$1 为非空 bcrypt 摘要（触发 CASE 将 must_change_pwd 置为 false），并同步清理受信浏览器
	st.execQueries = nil
	st.execArgs = nil
	if err := svc.ResetPwd(superCtx, 1, "new-login-pwd-32chars-xxxxxxxxxx", ""); err != nil {
		t.Fatalf("修改登录密码失败: %v", err)
	}
	q2, args2 := findAdminUpdate()
	if !strings.Contains(q2, "must_change_pwd = CASE WHEN $1 <> '' THEN false ELSE must_change_pwd END") {
		t.Fatalf("UPDATE db_sys_admin 缺少 must_change_pwd 条件清理子句: %s", q2)
	}
	if len(args2) != 3 {
		t.Fatalf("期望 3 个绑定参数，实际 %d", len(args2))
	}
	if s1, ok := args2[0].Value.(string); !ok || !utils.IsBcryptHash(s1) {
		t.Fatalf("修改登录密码时 $1 应为非空 bcrypt 摘要以清零 must_change_pwd，实际 %#v", args2[0].Value)
	}
	if s2, ok := args2[1].Value.(string); !ok || s2 != "" {
		t.Fatalf("未改二次密码时 $2 应为空串，实际 %#v", args2[1].Value)
	}
	if !hasTrustedDelete(st.execQueries) {
		t.Fatalf("修改登录密码后应在同一事务内清理 db_sys_trusted")
	}
}
