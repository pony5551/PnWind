// 文件职责：用户端个人中心数据库读写服务，按请求超时上下文仅操作当前登录用户本人行。
package sysuser

import (
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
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
	err = pnctx.DB.GetContext(ctx, &p, `select user_id, name, type, email, phone, last_login_ip, last_login_at, created_at
		from db_sys_users where user_id=$1 and deleted_at is null`, userId)
	return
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
