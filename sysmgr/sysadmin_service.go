package sysmgr

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/session"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysAdminService 管理员管理页的服务（管理员表 db_sys_admin）
type SysAdminService struct {
	pageservice.PageService
}

// SysAdminListData 管理员列表分页数据
type SysAdminListData struct {
	List []models.SysAdmin `json:"list"`
	models.PageData
}

// SysAdminListRoot 管理员列表响应根结构
type SysAdminListRoot struct {
	Data SysAdminListData
}

// ReadList 查询管理员列表（分页），结合服务端可信 DataScope 实施部门隔离，复用 utils.QueryPage（total=0 短路列表查询）。
func (c *SysAdminService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysAdminListRoot, params models.SysAdminSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, _ := params.Normalize(models.DefaultPageSize)
	dbParams := map[string]any{}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	// 解析服务端可信部门可见范围（绝不信任客户端入参代替服务端权限过滤）
	scope, err := utils.ResolveAdminScope(ctx, pnctx.DB, pnctx)
	if err != nil {
		return err
	}

	// 超级管理员可见全部用户(含已删除)，其他用户仅见未删除且处于其可见部门范围内的数据
	strWhere := " WHERE deleted_at IS NULL"
	if scope.IsSuperAdmin {
		strWhere = " WHERE 1=1"
	}
	scopeClause, err := utils.ScopeDeptClause(scope, "dept_id", dbParams)
	if err != nil {
		return err
	}
	strWhere += scopeClause

	if params.Username != "" {
		dbParams["username"] = utils.EscapeLikeParam(params.Username)
		strWhere += ` AND (username LIKE @username ESCAPE '\' OR real_name LIKE @username ESCAPE '\')`
	}
	if params.Phone != "" {
		dbParams["phone"] = utils.EscapeLikeParam(params.Phone)
		strWhere += ` AND phone LIKE @phone ESCAPE '\'`
	}
	if params.Status != "" {
		if sv, perr := strconv.Atoi(params.Status); perr == nil {
			dbParams["status"] = sv
		} else {
			dbParams["status"] = params.Status
		}
		strWhere += " AND status=@status"
	}
	if params.DeptId > 0 {
		dbParams["dept_id"] = params.DeptId
		strWhere += " AND dept_id=@dept_id"
	}

	// 查询总数与列表（仅返回 totp_on 布尔状态与 auth_src，绝不查询或暴露明文 totp_secret）
	countSQL := "SELECT COUNT(*) FROM db_sys_admin" + strWhere
	listSQL := "SELECT id, user_id, username, real_name, gender, avatar, dept_id, " +
		"roles, phone, email, status, remark, auth_src, " +
		"totp_secret <> '' AS totp_on, created_at, deleted_at " +
		"FROM db_sys_admin" + strWhere +
		" ORDER BY id DESC LIMIT @limit OFFSET @offset"
	page, err := utils.QueryPage[models.SysAdmin](ctx, pnctx.DB, countSQL, listSQL, dbParams, utils.PageParams{
		CurrentPage: params.CurrentPage,
		PageSize:    limit,
	})
	if err != nil {
		return err
	}
	dataRoot.Data.Total = page.Total
	dataRoot.Data.List = page.List
	dataRoot.Data.PageSize = page.PageSize
	dataRoot.Data.CurrentPage = page.CurrentPage
	return nil
}

// Insert 新增用户：
//   - 使用数据库序列 db_sys_admin_id_seq 原子分配主键与 user_id，杜绝并发新增撞键；
//   - 校验头像白名单、服务端部门可见范围及 RBAC 角色可分配性（防越级赋权）；
//   - 未填写密码时使用 crypto/rand 生成 16 位高熵随机密码（取代可预测的 userId+"888"），
//     并对前端约定的三重 MD5 串再做服务端 bcrypt 加盐慢哈希后入库；返回仅展示一次的随机初始密码（自定义密码时返回空串）。
func (c *SysAdminService) Insert(pnctx *pncontext.PnContext, form *models.SysAdminForm) (generatedPwd string, err error) {
	if err = utils.ValidateAvatar(form.Avatar); err != nil {
		return "", err
	}
	roles := form.Roles
	if roles == nil {
		roles = []string{}
	}

	pass := form.Password
	pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, "")
	if pass == "" {
		generatedPwd, err = utils.RandomPassword(16)
		if err != nil {
			return "", err
		}
		pass = generatedPwd
	} else if pwdMode == utils.PwdModePlain {
		if err = utils.ValidatePasswordInput(pass, pwdMode); err != nil {
			return "", pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
		}
	}
	var storedHash string
	if pwdMode == utils.PwdModePlain {
		storedHash, err = utils.HashPasswordArgon2id(pass)
	} else {
		// 兼容未携带 plain 头的传统调用方：先算三重 MD5 再做 bcrypt
		clientHash := util.Md5(util.Md5(util.Md5(pass)))
		storedHash, err = utils.HashPassword(clientHash)
	}
	if err != nil {
		return "", err
	}

	err = pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !utils.CheckDeptInScope(scope, form.DeptId) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权在超出自身部门范围的部门下新增管理员")
		}
		if err := utils.EnsureRolesAssignable(ctx, tx, pnctx, 0, roles); err != nil {
			return err
		}

		nextId, err := database.GetScalar[int64](ctx, tx, "SELECT nextval('db_sys_admin_id_seq')")
		if err != nil {
			return err
		}
		userId := fmt.Sprintf("u%d", nextId)

		// 创建时间 created_at 由表上的默认值填；显式写入与序列一致的 id 和 user_id
		_, err = tx.Exec(ctx,
			`INSERT INTO db_sys_admin
			(id, roles, user_id, username, real_name, gender, password,
			 phone, email, status, avatar, dept_id, remark, created_ip)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			nextId, database.Array(roles), userId, form.Username, form.RealName, form.Gender, storedHash,
			form.Phone, form.Email, form.Status, form.Avatar, form.DeptId, form.Remark, pnctx.IP(),
		)
		return c.dupErr(err)
	})
	if err != nil {
		return "", err
	}
	return generatedPwd, nil
}

// dupErr 用户名或用户编号与别的管理员重复时，换成说得出原因的提示；别的错误原样返回
func (c *SysAdminService) dupErr(err error) error {
	return utils.DupErr(err, map[string]string{
		"db_sys_admin_username_key": "用户名已存在",
		"db_sys_admin_user_id_key":  "用户编号冲突，请重试",
	})
}

// Update 修改用户（不更改密码）：
//   - 事务内行锁读取原记录，保护 superadmin 不被非超管修改，校验原/新部门均在 DataScope 内；
//   - 若请求尝试修改 roles，须额外持有 m_sysadmin:rolesave 权限并通过 RBAC 子集守卫，防借编辑接口越权提权；
//   - 若请求尝试修改 status，须额外持有 m_sysadmin:switch 权限且禁止停用 superadmin；
//   - 状态变为非启用或角色变更时，在同一事务内立即吊销旧令牌并在提交后踢断对应 WebSocket 会话。
func (c *SysAdminService) Update(pnctx *pncontext.PnContext, form *models.SysAdminForm) error {
	if form.Id <= 0 {
		return fmt.Errorf("id不能为空")
	}
	if err := utils.ValidateAvatar(form.Avatar); err != nil {
		return err
	}
	roles := form.Roles
	if roles == nil {
		roles = []string{}
	}

	var (
		kicked      []string
		refreshUID  string
		deptChanged bool
	)
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		type adminSnap struct {
			UserId string               `db:"user_id"`
			DeptId int64                `db:"dept_id"`
			Status int                  `db:"status"`
			Roles  database.StringArray `db:"roles"`
		}
		cur, err := database.Get[adminSnap](ctx, tx, "SELECT user_id, dept_id, status, roles FROM db_sys_admin WHERE id=$1 FOR UPDATE", form.Id)
		if err != nil {
			if database.IsNoRows(err) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
			}
			return err
		}
		refreshUID = cur.UserId
		deptChanged = form.DeptId != cur.DeptId

		// 保护 superadmin 及权限高于当前操作者的管理员账号不被越权修改
		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, []int64{form.Id}, true); err != nil {
			return err
		}

		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !utils.CheckDeptInScope(scope, cur.DeptId) || !utils.CheckDeptInScope(scope, form.DeptId) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权操作超出自身部门范围的管理员")
		}

		rolesChanged := !utils.SameStringSet(roles, cur.Roles)
		statusChanged := form.Status != cur.Status

		if rolesChanged {
			if cur.UserId == utils.SuperAdminUserID {
				return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员角色受保护，禁止修改")
			}
			if !utils.CallerHasPerm(pnctx, "m_sysadmin:rolesave") {
				return pncontext.NewError(utils.Resp_code_authFail30002, "您没有修改管理员角色的权限")
			}
			if err := utils.EnsureRolesAssignable(ctx, tx, pnctx, form.Id, roles); err != nil {
				return err
			}
		}
		if statusChanged {
			if cur.UserId == utils.SuperAdminUserID && form.Status != 1 {
				return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员账号受保护，禁止停用或禁用")
			}
			if !utils.CallerHasPerm(pnctx, "m_sysadmin:switch") {
				return pncontext.NewError(utils.Resp_code_authFail30002, "您没有切换管理员状态的权限")
			}
		}

		_, err = tx.Exec(ctx,
			`UPDATE db_sys_admin SET
			 username=$1, real_name=$2, gender=$3,
			 phone=$4, email=$5, status=$6,
			 roles=$7, avatar=$8, dept_id=$9, remark=$10
			 WHERE id=$11`,
			form.Username, form.RealName, form.Gender,
			form.Phone, form.Email, form.Status,
			database.Array(roles), form.Avatar, form.DeptId, form.Remark,
			form.Id,
		)
		if err = c.dupErr(err); err != nil {
			return err
		}
		if form.Status != 1 {
			if err := utils.DropAdminTrustedByIDs(ctx, tx, form.Id); err != nil {
				return err
			}
		}
		if form.Status != 1 || rolesChanged {
			kicked, err = utils.DropAdminTokensByIDs(ctx, tx, form.Id)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(kicked) > 0 {
		utils.NotifyKickUsers(kicked)
	} else if deptChanged && refreshUID != "" {
		// 管理员仅变更部门时刷新全集群会话缓存中的内联 DeptID，不踢断其在线连接
		session.Default().InvalidateUsers(context.Background(), false, refreshUID)
	}
	return nil
}

// Delete 批量逻辑删除用户（deleted_at 记下删除时间；已经删除的不再改，留着第一次删除的时间）。
// 保护 superadmin、校验部门数据范围，并在同一事务内吊销在线令牌与踢断 WS，使用 ANY($1) 参数化数组。
func (c *SysAdminService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var kicked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, ids, false); err != nil {
			return err
		}
		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted {
			deptIDs, err := database.SelectScalar[int64](ctx, tx, "SELECT dept_id FROM db_sys_admin WHERE id = ANY($1)", database.Array(ids))
			if err != nil {
				return err
			}
			for _, d := range deptIDs {
				if !utils.CheckDeptInScope(scope, d) {
					return pncontext.NewError(utils.Resp_code_authFail30002, "无权删除超出自身部门范围的管理员")
				}
			}
		}

		if _, err := tx.Exec(ctx,
			"UPDATE db_sys_admin SET deleted_at=CURRENT_TIMESTAMP WHERE deleted_at IS NULL AND id = ANY($1)",
			database.Array(ids),
		); err != nil {
			return err
		}
		if err := utils.DropAdminTrustedByIDs(ctx, tx, ids...); err != nil {
			return err
		}
		kicked, err = utils.DropAdminTokensByIDs(ctx, tx, ids...)
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// SwitchState 切换用户启用/停用状态：保护 superadmin、校验部门范围；停用时在同一事务内使既有令牌与 WS 立即失效。
func (c *SysAdminService) SwitchState(pnctx *pncontext.PnContext, id int64, state int) error {
	var kicked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, []int64{id}, false); err != nil {
			return err
		}
		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted {
			deptID, err := database.GetScalar[int64](ctx, tx, "SELECT dept_id FROM db_sys_admin WHERE id=$1", id)
			if err != nil {
				if database.IsNoRows(err) {
					return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
				}
				return err
			}
			if !utils.CheckDeptInScope(scope, deptID) {
				return pncontext.NewError(utils.Resp_code_authFail30002, "无权切换超出自身部门范围的管理员状态")
			}
		}

		if _, err := tx.Exec(ctx, "UPDATE db_sys_admin SET status=$1 WHERE id=$2", state, id); err != nil {
			return err
		}
		if state != 1 {
			if err := utils.DropAdminTrustedByIDs(ctx, tx, id); err != nil {
				return err
			}
			kicked, err = utils.DropAdminTokensByIDs(ctx, tx, id)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// ResetPwd 重置用户的登录密码、二次密码：给了哪个改哪个，空串的不动。
// 两个值由前端提交三重 MD5 串，服务端统一经 bcrypt 加盐慢哈希入库，并在同一事务内立即吊销该管理员的既有在线会话；
// 仅当本次确实修改了登录密码（newPwd 非空）时同步清除 must_change_pwd，仅改二次密码时保持不变。
func (c *SysAdminService) ResetPwd(pnctx *pncontext.PnContext, id int64, newPwd, newPwd2 string) error {
	if newPwd == "" && newPwd2 == "" {
		return fmt.Errorf("密码不能为空")
	}
	pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, "")
	var hashed1, hashed2 string
	var err error
	if newPwd != "" {
		if pwdMode == utils.PwdModePlain {
			if err = utils.ValidatePasswordInput(newPwd, pwdMode); err != nil {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
			}
		}
		hashed1, err = utils.HashPasswordForMode(newPwd, pwdMode)
		if err != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
		}
	}
	if newPwd2 != "" {
		if pwdMode == utils.PwdModePlain {
			if err = utils.ValidatePasswordInput(newPwd2, pwdMode); err != nil {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
			}
		}
		hashed2, err = utils.HashPasswordForMode(newPwd2, pwdMode)
		if err != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
		}
	}

	var kicked []string
	err = pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		// superadmin 密码仅允许本人重置，严禁次级管理员接管超管
		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, []int64{id}, true); err != nil {
			return err
		}
		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted {
			deptID, err := database.GetScalar[int64](ctx, tx, "SELECT dept_id FROM db_sys_admin WHERE id=$1", id)
			if err != nil {
				if database.IsNoRows(err) {
					return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
				}
				return err
			}
			if !utils.CheckDeptInScope(scope, deptID) {
				return pncontext.NewError(utils.Resp_code_authFail30002, "无权重置超出自身部门范围的管理员密码")
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE db_sys_admin
			SET password        = COALESCE(NULLIF($1,''), password),
			    password2       = COALESCE(NULLIF($2,''), password2),
			    must_change_pwd = CASE WHEN $1 <> '' THEN false ELSE must_change_pwd END
			WHERE id = $3`, hashed1, hashed2, id); err != nil {
			return err
		}
		// 改密后立即吊销所有旧令牌与在线 WebSocket 连接；重置登录密码时同步清空 30 天免 2FA 受信浏览器
		if newPwd != "" {
			if err := utils.DropAdminTrustedByIDs(ctx, tx, id); err != nil {
				return err
			}
		}
		kicked, err = utils.DropAdminTokensByIDs(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// ResetTotp 重置/关闭指定管理员的两步验证（2FA）：
//   - 单事务内以 FOR UPDATE 行锁读取目标管理员快照，防并发重复重置或状态竞态；
//   - 禁止自重置（防会话劫持绕过本人当前验证码关闭 2FA），须由其他具备权限的管理员操作；
//   - 依次校验高权限/superadmin 保护（EnsureNotProtectedAdmin）与部门 DataScope 隔离，防跨范围探针与越权；
//   - 校验已删除状态、账号来源（外部登录无本地 TOTP）与开关态（未开启 2FA 不执行无意义踢线）；
//   - 单事务内原子清空 totp_secret、清除 db_sys_trusted 受信浏览器并吊销 db_sys_tokenlist 在线令牌；
//   - 仅在事务提交成功后调用 authservice.TotpReset 释放内存锁定/防重放计数并踢断在线 WebSocket。
func (c *SysAdminService) ResetTotp(pnctx *pncontext.PnContext, id int64) error {
	if id <= 0 {
		return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员ID无效")
	}

	var targetUserId string
	var kicked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		type adminTotpSnap struct {
			UserId     string     `db:"user_id"`
			DeptId     int64      `db:"dept_id"`
			AuthSrc    string     `db:"auth_src"`
			TotpSecret string     `db:"totp_secret"`
			DeletedAt  *time.Time `db:"deleted_at"`
		}
		cur, err := database.Get[adminTotpSnap](ctx, tx,
			"SELECT user_id, dept_id, auth_src, totp_secret, deleted_at FROM db_sys_admin WHERE id = $1 FOR UPDATE",
			id,
		)
		if err != nil {
			if database.IsNoRows(err) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
			}
			return err
		}

		// 1. 禁止自重置（必须由本人前往个人中心通过当前验证码关闭，防会话劫持绕过 2FA）
		if callerUID := utils.CallerUserID(pnctx); callerUID != "" && cur.UserId == callerUID {
			return pncontext.NewError(utils.Resp_code_authFail30002, "不能在此重置自己的两步验证，请前往个人中心通过验证码关闭")
		}

		// 2. 高权限与 superadmin 保护（allowSelf=false，阻止非超管重置超管、r_AdminSuper 及更高权限账号的 2FA）
		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, []int64{id}, false); err != nil {
			return err
		}

		// 3. 部门 DataScope 隔离校验（置于业务态判断之前，防非授权管理员探测跨部门账号的删除或 2FA 状态）
		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted && !utils.CheckDeptInScope(scope, cur.DeptId) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权重置超出自身部门范围的管理员两步验证")
		}

		// 4. 目标账号删除态、来源与两步验证开关态校验
		if cur.DeletedAt != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "已删除的管理员无需重置两步验证")
		}
		if cur.AuthSrc != "" {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "外部登录账号未启用本地两步验证")
		}
		if cur.TotpSecret == "" {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "该管理员当前未开启两步验证")
		}

		// 5. 原子清理：清空密钥 → 删除 30 天免 2FA 受信浏览器 → 吊销全部在线令牌
		if _, err := tx.Exec(ctx,
			"UPDATE db_sys_admin SET totp_secret = '' WHERE id = $1 AND totp_secret <> ''",
			id,
		); err != nil {
			return err
		}
		if err := utils.DropAdminTrustedByIDs(ctx, tx, id); err != nil {
			return err
		}
		kicked, err = utils.DropAdminTokensByIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		targetUserId = cur.UserId
		return nil
	})
	if err != nil {
		return err
	}
	// 事务提交成功后再清除进程内存 TOTP 失败锁定/防重放状态并踢断在线 WebSocket，避免回滚引入副作用
	authservice.TotpReset(targetUserId)
	utils.NotifyKickUsers(kicked)
	return nil
}

// SetAvatar 保存 base64 头像（校验图片格式白名单、保护 superadmin 及部门数据范围）
func (c *SysAdminService) SetAvatar(pnctx *pncontext.PnContext, id int64, avatar string) error {
	if err := utils.ValidateAvatar(avatar); err != nil {
		return err
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	if err := utils.EnsureNotProtectedAdmin(ctx, pnctx.DB, pnctx, []int64{id}, true); err != nil {
		return err
	}
	scope, err := utils.ResolveAdminScope(ctx, pnctx.DB, pnctx)
	if err != nil {
		return err
	}
	if !scope.Unrestricted {
		deptID, err := database.GetScalar[int64](ctx, pnctx.DB, "SELECT dept_id FROM db_sys_admin WHERE id=$1", id)
		if err != nil {
			if database.IsNoRows(err) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
			}
			return err
		}
		if !utils.CheckDeptInScope(scope, deptID) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权修改超出自身部门范围的管理员头像")
		}
	}

	_, err = pnctx.DB.Exec(ctx, "UPDATE db_sys_admin SET avatar=$1 WHERE id=$2", avatar, id)
	return err
}

// RoleSave 保存用户角色分配（更新 roles TEXT[]）：
// 保护 superadmin、校验部门范围与 RBAC 子集可分配性，并在同一事务内立即吊销目标管理员旧令牌与 WS。
func (c *SysAdminService) RoleSave(pnctx *pncontext.PnContext, id int64, roles []string) error {
	if roles == nil {
		roles = []string{}
	}
	var kicked []string
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.EnsureNotProtectedAdmin(ctx, tx, pnctx, []int64{id}, false); err != nil {
			return err
		}
		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted {
			deptID, err := database.GetScalar[int64](ctx, tx, "SELECT dept_id FROM db_sys_admin WHERE id=$1", id)
			if err != nil {
				if database.IsNoRows(err) {
					return pncontext.NewError(utils.Resp_code_paramParsel20002, "管理员不存在")
				}
				return err
			}
			if !utils.CheckDeptInScope(scope, deptID) {
				return pncontext.NewError(utils.Resp_code_authFail30002, "无权分配超出自身部门范围的管理员角色")
			}
		}
		if err := utils.EnsureRolesAssignable(ctx, tx, pnctx, id, roles); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE db_sys_admin SET roles=$1 WHERE id=$2", database.Array(roles), id); err != nil {
			return err
		}
		kicked, err = utils.DropAdminTokensByIDs(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// RoleList 获取启用角色列表（用于前端下拉选择）
// parentId > 0 时只返回指定上级角色的子角色，否则返回全部
func (c *SysAdminService) RoleList(pnctx *pncontext.PnContext, parentId int64) (list []models.SysRoleSimple, err error) {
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

// DeptList 获取全部部门（前端自行构建树结构）
func (c *SysAdminService) DeptList(pnctx *pncontext.PnContext) (list []models.SysDept, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	list, err = database.Select[models.SysDept](ctx, pnctx.DB,
		"SELECT id, parent_id, name, sort, status FROM db_sys_dept ORDER BY sort ASC, id ASC LIMIT 10000")
	if list == nil {
		list = []models.SysDept{}
	}
	return
}
