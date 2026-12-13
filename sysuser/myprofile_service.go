// 文件职责：用户端个人中心数据库读写服务，按请求超时上下文仅操作当前登录用户本人行。
package sysuser

import (
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"
	"github.com/pony5551/PnWind/sysuser/models"
)

// MyProfileService 用户的个人中心的服务：每个方法只碰传进来的那个用户编号（控制器从登录信息里取的）自己的那一行
type MyProfileService struct {
	pageservice.PageService
}

// Get 自己的资料；账号不在了（被删除）返回 sql.ErrNoRows
func (c *MyProfileService) Get(pnctx *pncontext.PnContext, userId string) (p models.MyProfile, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	err = pnctx.DB.GetContext(ctx, &p, `select user_id, name, avatar, type, email, phone, remark,
		last_login_ip, last_login_at, created_at, (pay_password <> '') as has_pay_pwd
		from db_sys_users where user_id=$1 and deleted_at is null`, userId)
	return
}

// Edit 更新当前登录普通用户本人的名称（name）与简介（remark）；账号不存在或已删除返回 false。
func (c *MyProfileService) Edit(pnctx *pncontext.PnContext, userId, name, remark string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	res, err := pnctx.DB.ExecContext(ctx,
		`UPDATE db_sys_users SET name=$1, remark=$2, updated_at=CURRENT_TIMESTAMP
		 WHERE user_id=$3 AND deleted_at IS NULL`,
		name, remark, userId)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetAvatar 更新当前登录普通用户本人的头像（调用方须先经 utils.ValidateAvatar 校验）；账号不存在或已删除返回 false。
func (c *MyProfileService) SetAvatar(pnctx *pncontext.PnContext, userId, avatar string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	res, err := pnctx.DB.ExecContext(ctx,
		`UPDATE db_sys_users SET avatar=$1, updated_at=CURRENT_TIMESTAMP
		 WHERE user_id=$2 AND deleted_at IS NULL`,
		avatar, userId)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Logs 分页读取当前登录普通用户本人的安全与操作日志（db_sys_logopt，强制限定 user_type=2 且 user_id=当前用户）。
func (c *MyProfileService) Logs(pnctx *pncontext.PnContext, userId string, params models.MyProfileLogSearchParams) (models.MyProfileLogPage, error) {
	page := params.CurrentPage
	if page <= 0 {
		page = 1
	}
	size := params.PageSize
	if size <= 0 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	offset := (page - 1) * size

	out := models.MyProfileLogPage{
		List:        []models.MyProfileLogItem{},
		PageSize:    size,
		CurrentPage: page,
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if err := pnctx.DB.GetContext(ctx, &out.Total,
		"SELECT COUNT(*) FROM db_sys_logopt WHERE user_type=$1 AND user_id=$2",
		sysmodels.UserTypeUser, userId); err != nil {
		return out, err
	}
	if out.Total == 0 {
		return out, nil
	}
	if err := pnctx.DB.SelectContext(ctx, &out.List,
		`SELECT id, type, events, details, ip, created_at
		 FROM db_sys_logopt
		 WHERE user_type=$1 AND user_id=$2
		 ORDER BY id DESC LIMIT $3 OFFSET $4`,
		sysmodels.UserTypeUser, userId, size, offset); err != nil {
		return out, err
	}
	return out, nil
}

// Password 自己现在的登录密码（库里存的那个值）；账号不在了返回 sql.ErrNoRows
func (c *MyProfileService) Password(pnctx *pncontext.PnContext, userId string) (password string, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	err = pnctx.DB.GetContext(ctx, &password, "select password from db_sys_users where user_id=$1 and deleted_at is null", userId)
	return
}

// SetPassword 把自己的登录密码从 old 换成 password，返回换了没有。
// 只在库里还是 old 的时候换：核对原密码和换密码之间密码被别处改了（管理员重置），这一次不算数
func (c *MyProfileService) SetPassword(pnctx *pncontext.PnContext, userId, old, password string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	res, err := pnctx.DB.ExecContext(ctx, `update db_sys_users set password=$1, updated_at=CURRENT_TIMESTAMP
		where user_id=$2 and password=$3 and deleted_at is null`, password, userId, old)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// myPayPwdAccount 修改/首次设置支付密码前需读取的最小口令字段集（登录密码 + 当前支付密码）。
type myPayPwdAccount struct {
	Password    string `db:"password"`
	PayPassword string `db:"pay_password"`
}

// PayPasswordAccount 读取当前普通用户的登录密码与支付密码摘要；账号不存在或已删除返回 sql.ErrNoRows。
func (c *MyProfileService) PayPasswordAccount(pnctx *pncontext.PnContext, userId string) (a myPayPwdAccount, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	err = pnctx.DB.GetContext(ctx, &a,
		"SELECT password, pay_password FROM db_sys_users WHERE user_id=$1 AND deleted_at IS NULL",
		userId)
	return
}

// SetPayPassword 按 CAS 条件将当前普通用户的支付密码由 oldPayPwd 更新为 newPayPwdHash，防止并发修改或管理员重置覆盖。
func (c *MyProfileService) SetPayPassword(pnctx *pncontext.PnContext, userId, oldPayPwd, newPayPwdHash string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	res, err := pnctx.DB.ExecContext(ctx,
		`UPDATE db_sys_users SET pay_password=$1, updated_at=CURRENT_TIMESTAMP
		 WHERE user_id=$2 AND pay_password=$3 AND deleted_at IS NULL`,
		newPayPwdHash, userId, oldPayPwd)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
