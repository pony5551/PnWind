package sysmgr

import (
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysUsersService 用户管理页的服务（用户表 db_sys_users）
type SysUsersService struct {
	pageservice.PageService
}

// SysUsersListData 用户列表分页数据
type SysUsersListData struct {
	List []SysUsersListItem `json:"list"`
	models.PageData
}

// SysUsersListRoot 用户列表响应根结构
type SysUsersListRoot struct {
	Data SysUsersListData
}

// SysUsersListItem 用户列表行（强类型零反射，附加前端表格 key，JSON 字段与既有接口完全一致）。
type SysUsersListItem struct {
	Key int64 `json:"key"`
	models.SysUsers
}

// ReadList 查询用户列表（分页，不返回密码字段，不含已删除的），复用 utils.QueryPage 并在零反射下组装强类型列表项。
func (c *SysUsersService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysUsersListRoot, params models.SysUsersSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, _, normSize, normPage := models.NormalizePage(params.PageSize, params.CurrentPage, models.DefaultPageSize)
	dbParams := map[string]any{}

	strWhere := " WHERE deleted_at IS NULL"
	if params.UserId != "" {
		dbParams["user_id"] = params.UserId
		strWhere += " AND user_id=@user_id"
	}
	if params.Name != "" {
		dbParams["name"] = utils.EscapeLikeParam(params.Name)
		strWhere += ` AND name LIKE @name ESCAPE '\'`
	}
	if params.Email != "" {
		dbParams["email"] = utils.EscapeLikeParam(params.Email)
		strWhere += ` AND email LIKE @email ESCAPE '\'`
	}
	if params.Phone != "" {
		dbParams["phone"] = utils.EscapeLikeParam(params.Phone)
		strWhere += ` AND phone LIKE @phone ESCAPE '\'`
	}
	if params.Type != 0 {
		dbParams["type"] = params.Type
		strWhere += " AND type=@type"
	}
	if params.Status != nil {
		dbParams["status"] = *params.Status
		strWhere += " AND status=@status"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	countSQL := "SELECT COUNT(*) FROM db_sys_users" + strWhere
	listSQL := `SELECT id, user_id, name, type, status, email, phone, roles,
config, verified_id, remark,
last_login_ip, last_login_at, created_ip, created_at, updated_at FROM db_sys_users` + strWhere +
		" ORDER BY id DESC LIMIT @limit OFFSET @offset"
	page, err := utils.QueryPage[models.SysUsers](ctx, pnctx.DB, countSQL, listSQL, dbParams, utils.PageParams{
		CurrentPage: normPage,
		PageSize:    limit,
	})
	if err != nil {
		return err
	}
	dataRoot.Data.Total = page.Total
	dataRoot.Data.PageSize = normSize
	dataRoot.Data.CurrentPage = normPage
	dataRoot.Data.List = make([]SysUsersListItem, len(page.List))
	for i := range page.List {
		dataRoot.Data.List[i] = SysUsersListItem{
			Key:      page.List[i].Id,
			SysUsers: page.List[i],
		}
	}
	return nil
}

// Insert 新增用户。user_id、created_at 由表上的默认值填；非空密码统一经服务端慢哈希入库；零反射直接走位置参数。
func (c *SysUsersService) Insert(pnctx *pncontext.PnContext, dataForm *models.SysUsersAddForm) (err error) {
	if dataForm.Config == "" {
		dataForm.Config = "{}"
	}
	if dataForm.Roles == nil {
		dataForm.Roles = database.StringArray{}
	}
	passwordHash := ""
	if dataForm.Password != "" {
		pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, "")
		if pwdMode == utils.PwdModePlain {
			if verr := utils.ValidatePasswordInput(dataForm.Password, pwdMode); verr != nil {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, verr.Error())
			}
		}
		hashedPwd, herr := utils.HashPasswordForMode(dataForm.Password, pwdMode)
		if herr != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, herr.Error())
		}
		passwordHash = hashedPwd
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if err := utils.EnsureUserRolesValid(ctx, pnctx.DB, dataForm.Roles); err != nil {
		return err
	}
	sqlStr := `INSERT INTO db_sys_users
(name, type, status, email, phone, roles, password, config, remark, created_ip)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
	_, err = pnctx.DB.Exec(ctx, sqlStr,
		dataForm.Name, dataForm.Type, dataForm.Status,
		dataForm.Email, dataForm.Phone, database.Array(dataForm.Roles),
		passwordHash, dataForm.Config, dataForm.Remark, pnctx.IP(),
	)
	return c.dupErr(err)
}

// Update 修改用户基本信息（不修改密码和实名信息）。
// 若状态改为非正常（status != 1）或角色变更，在同一事务内吊销该用户的在线令牌并在提交后踢断 WS 会话；
// 状态改为非正常时，提交后额外经 SysExtension 通知实现了 UsersBlocked 的扩展模块（即使用户当前未登录网页也照常通知）。
func (c *SysUsersService) Update(pnctx *pncontext.PnContext, dataForm *models.SysUsersEditForm) error {
	if dataForm.Config == "" {
		dataForm.Config = "{}"
	}
	if dataForm.Roles == nil {
		dataForm.Roles = database.StringArray{}
	}
	var kicked []string
	var blocked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		type userCur struct {
			UserId string               `db:"user_id"`
			Roles  database.StringArray `db:"roles"`
		}
		cur, err := database.Get[userCur](ctx, tx, "SELECT user_id, roles FROM db_sys_users WHERE id=$1 FOR UPDATE", dataForm.Id)
		if err != nil {
			return err
		}
		if err := utils.EnsureUserRolesValid(ctx, tx, dataForm.Roles); err != nil {
			return err
		}
		rolesChanged := !utils.SameStringSet(cur.Roles, dataForm.Roles)

		sqlStr := `UPDATE db_sys_users SET
name=$1, type=$2, status=$3,
email=$4, phone=$5, roles=$6,
config=$7, remark=$8,
updated_at=CURRENT_TIMESTAMP
WHERE id=$9`
		if _, err := tx.Exec(ctx, sqlStr,
			dataForm.Name, dataForm.Type, dataForm.Status,
			dataForm.Email, dataForm.Phone, database.Array(dataForm.Roles),
			dataForm.Config, dataForm.Remark, dataForm.Id,
		); err != nil {
			return c.dupErr(err)
		}
		if dataForm.Status != 1 || rolesChanged {
			var err error
			kicked, err = utils.DropUserTokensByIDs(ctx, tx, dataForm.Id)
			if err != nil {
				return err
			}
		}
		if dataForm.Status != 1 && cur.UserId != "" {
			blocked = []string{cur.UserId}
		}
		return nil
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	usersBlocked(blocked)
	return nil
}

// usersBlockedHandler 业务扩展模块可选实现的鸭子类型接口：
// 注册进 core.GConfig.SysExtension 的扩展对象只要实现了 UsersBlocked(userIDs []string)，
// 在管理员将普通用户置为非正常状态（待审核/冻结/注销）或软删除用户且事务提交成功后就会收到通知，
// 以便即时断开该用户名下的在线长连接或释放业务资源（模块间完全解耦，无需互相 import）。
// 注意：在请求协程内同步调用，回调内不应执行长时间阻塞操作，错误请自行记录日志；多个扩展间不保证调用先后顺序。
type usersBlockedHandler interface {
	UsersBlocked(userIDs []string)
}

// usersBlocked 在事务提交后通知所有实现 usersBlockedHandler 的系统扩展模块及多播事件总线；空切片直接短路返回。
func usersBlocked(userIDs []string) {
	if len(userIDs) == 0 {
		return
	}
	var handlers []usersBlockedHandler
	core.RangeExt[usersBlockedHandler](core.GConfig, func(_ string, h usersBlockedHandler) bool {
		handlers = append(handlers, h)
		return true
	})
	for _, h := range handlers {
		h.UsersBlocked(append([]string(nil), userIDs...))
	}
	hooks.Default.EmitUserChanged(hooks.UserEvent{UserIDs: userIDs, Action: "disabled"})
}

// dupErr 邮箱、手机号和别的用户重复时，把数据库的唯一冲突换成说得出原因的提示（-20002，不记日志）；别的错误原样返回
func (c *SysUsersService) dupErr(err error) error {
	return utils.DupErr(err, map[string]string{
		"db_sys_users_email_key": "邮箱已被其他用户使用",
		"db_sys_users_phone_key": "手机号已被其他用户使用",
	})
}

// RoleList 获取启用角色列表（按 parentId 过滤，parentId>0 时过滤，否则返回全部）
func (c *SysUsersService) RoleList(pnctx *pncontext.PnContext, parentId int64) (list []models.SysRoleSimple, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if parentId > 0 {
		list, err = database.Select[models.SysRoleSimple](ctx, pnctx.DB,
			"SELECT id, name, code FROM db_sys_role WHERE status=1 AND parent_id=$1 ORDER BY sort ASC, id ASC LIMIT 10000",
			parentId)
	} else {
		list, err = database.Select[models.SysRoleSimple](ctx, pnctx.DB,
			"SELECT id, name, code FROM db_sys_role WHERE status=1 ORDER BY sort ASC, id ASC LIMIT 10000")
	}
	if list == nil {
		list = []models.SysRoleSimple{}
	}
	return
}

// ResetPassword 重置用户登录密码：服务端统一经 bcrypt 加盐慢哈希入库，
// 在同一事务内立即吊销该用户在线令牌并在提交后踢断 WS 会话（换密不触发 usersBlocked）。
func (c *SysUsersService) ResetPassword(pnctx *pncontext.PnContext, dataForm *models.SysUsersResetPwdForm) error {
	if dataForm.Password == "" {
		return nil
	}
	pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, "")
	if pwdMode == utils.PwdModePlain {
		if err := utils.ValidatePasswordInput(dataForm.Password, pwdMode); err != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
		}
	}
	hashed, err := utils.HashPasswordForMode(dataForm.Password, pwdMode)
	if err != nil {
		return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
	}

	var kicked []string
	err = pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if _, err := tx.Exec(ctx,
			"UPDATE db_sys_users SET password=$1, updated_at=CURRENT_TIMESTAMP WHERE id=$2",
			hashed, dataForm.Id); err != nil {
			return err
		}
		var err error
		kicked, err = utils.DropUserTokensByIDs(ctx, tx, dataForm.Id) // 改登录密码时吊销在线令牌，不通知 usersBlocked
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// Delete 批量软删除用户（deleted_at 记下删除时间，不物理删除；已经删除的不再改，留着第一次删除的时间），
// 在同一事务内吊销对应用户在线令牌，使用 ANY($1) 参数化数组，提交后踢断 WS 并经 SysExtension 通知各扩展模块（usersBlocked）。
func (c *SysUsersService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var kicked []string
	var blocked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if _, err := tx.Exec(ctx,
			"UPDATE db_sys_users SET deleted_at=CURRENT_TIMESTAMP, updated_at=CURRENT_TIMESTAMP WHERE deleted_at IS NULL AND id = ANY($1)",
			database.Array(ids),
		); err != nil {
			return err
		}
		var err error
		blocked, err = database.SelectScalar[string](ctx, tx, "SELECT user_id FROM db_sys_users WHERE id = ANY($1)", database.Array(ids))
		if err != nil {
			return err
		}
		kicked, err = utils.DropUserTokensByIDs(ctx, tx, ids...)
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	usersBlocked(blocked)
	return nil
}
