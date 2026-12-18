// 文件职责：用户端个人中心数据库读写服务，按请求超时上下文仅操作当前登录用户本人行。
package sysuser

import (
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/logutils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"
	"github.com/pony5551/PnWind/sysuser/models"
)

// MyProfileService 用户的个人中心的服务：每个方法只碰传进来的那个用户编号（控制器从登录信息里取的）自己的那一行
type MyProfileService struct {
	pageservice.PageService
}

// Get 自己的资料；账号不在了（被删除）返回 pgx.ErrNoRows
func (c *MyProfileService) Get(pnctx *pncontext.PnContext, userId string) (p models.MyProfile, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return database.Get[models.MyProfile](ctx, pnctx.DB, `select user_id, name, avatar, type, email, phone, remark,
		last_login_ip, last_login_at, created_at
		from db_sys_users where user_id=$1 and deleted_at is null`, userId)
}

// Edit 更新当前登录普通用户本人的名称（name）与简介（remark）；账号不存在或已删除返回 false。
func (c *MyProfileService) Edit(pnctx *pncontext.PnContext, userId, name, remark string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx,
		`UPDATE db_sys_users SET name=$1, remark=$2, updated_at=CURRENT_TIMESTAMP
		 WHERE user_id=$3 AND deleted_at IS NULL`,
		name, remark, userId)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// SetAvatar 更新当前登录普通用户本人的头像（调用方须先经 utils.ValidateAvatar 校验）；账号不存在或已删除返回 false。
func (c *MyProfileService) SetAvatar(pnctx *pncontext.PnContext, userId, avatar string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx,
		`UPDATE db_sys_users SET avatar=$1, updated_at=CURRENT_TIMESTAMP
		 WHERE user_id=$2 AND deleted_at IS NULL`,
		avatar, userId)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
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
	logutils.Flush(ctx)
	total, err := database.GetScalar[int64](ctx, pnctx.DB,
		"SELECT COUNT(*) FROM db_sys_logopt WHERE user_type=$1 AND user_id=$2",
		sysmodels.UserTypeUser, userId)
	if err != nil {
		return out, err
	}
	out.Total = total
	if out.Total == 0 {
		return out, nil
	}
	list, err := database.Select[models.MyProfileLogItem](ctx, pnctx.DB,
		`SELECT id, type, events, details, ip, created_at
		 FROM db_sys_logopt
		 WHERE user_type=$1 AND user_id=$2
		 ORDER BY id DESC LIMIT $3 OFFSET $4`,
		sysmodels.UserTypeUser, userId, size, offset)
	if err != nil {
		return out, err
	}
	out.List = list
	return out, nil
}

// Password 自己现在的登录密码（库里存的那个值）；账号不在了返回 pgx.ErrNoRows
func (c *MyProfileService) Password(pnctx *pncontext.PnContext, userId string) (password string, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return database.GetScalar[string](ctx, pnctx.DB, "select password from db_sys_users where user_id=$1 and deleted_at is null", userId)
}

// SetPassword 把自己的登录密码从 old 换成 password，返回换了没有。
// 只在库里还是 old 的时候换：核对原密码和换密码之间密码被别处改了（管理员重置），这一次不算数
func (c *MyProfileService) SetPassword(pnctx *pncontext.PnContext, userId, old, password string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx, `update db_sys_users set password=$1, updated_at=CURRENT_TIMESTAMP
		where user_id=$2 and password=$3 and deleted_at is null`, password, userId, old)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
