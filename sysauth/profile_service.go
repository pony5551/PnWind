package sysauth

import (
	"time"

	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysauth/models"

	"github.com/jmoiron/sqlx"
	pg "github.com/lib/pq"
)

// ProfileService 个人中心的服务：每个方法只碰当前登录的人（pnctx.UserId()）自己的数据
type ProfileService struct {
	pageservice.PageService
}

// profileAccount 改两步验证之前要看的：用户名（拼验证器的地址）、来源（外部账号不能改）、现在的密钥
type profileAccount struct {
	Username   string `db:"username"`
	AuthSrc    string `db:"auth_src"`
	TotpSecret string `db:"totp_secret"`
}

// Get 自己的资料
func (c *ProfileService) Get(pnctx *pncontext.PnContext) (p models.Profile, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	err = pnctx.DB.GetContext(ctx, &p, `select user_id, username, real_name, email, phone, auth_src, totp_secret <> '' as totp_on
		from db_sys_admin where user_id=$1 and deleted_at is null`, pnctx.UserId())
	return
}

// Account 自己的用户名、来源、两步验证密钥
func (c *ProfileService) Account(pnctx *pncontext.PnContext) (a profileAccount, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	err = pnctx.DB.GetContext(ctx, &a, "select username, auth_src, totp_secret from db_sys_admin where user_id=$1 and deleted_at is null", pnctx.UserId())
	return
}

// EnableTotp 存上两步验证的密钥。只在本地账号、而且还没开的时候存：已经开了的要先关（关要验现在的验证码），
// 不然拿到一次登录状态的人能不知道原来的密钥就把它换掉。返回 false 是没存（已经开了，或者是外部账号）
func (c *ProfileService) EnableTotp(pnctx *pncontext.PnContext, secret string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	res, err := pnctx.DB.ExecContext(ctx, "update db_sys_admin set totp_secret=$1 where user_id=$2 and auth_src='' and totp_secret=''", secret, pnctx.UserId())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DisableTotp 关两步验证，同时删掉自己全部的受信浏览器（以后再开，原来信任过的浏览器也要重新验）。
// 只在密钥还是验证码对上的那一个时才关
func (c *ProfileService) DisableTotp(pnctx *pncontext.PnContext, secret string) error {
	userId := pnctx.UserId()
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return pnctx.Tx(func(tx *sqlx.Tx) error {
		if _, err := tx.ExecContext(ctx, "update db_sys_admin set totp_secret='' where user_id=$1 and totp_secret=$2", userId, secret); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "delete from db_sys_trusted where user_id=$1", userId)
		return err
	})
}

// TrustedList 自己没过期的受信浏览器，最近用过的在前；顺手删掉自己已经过期的
func (c *ProfileService) TrustedList(pnctx *pncontext.PnContext) ([]models.Trusted, error) {
	userId, now := pnctx.UserId(), time.Now()
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if _, err := pnctx.DB.ExecContext(ctx, "delete from db_sys_trusted where user_id=$1 and expires_at <= $2", userId, now); err != nil {
		return nil, err
	}
	list := []models.Trusted{}
	err := pnctx.DB.SelectContext(ctx, &list, `select id, name, ip, created_at, last_used_at, expires_at from db_sys_trusted
		where user_id=$1 and expires_at > $2 order by last_used_at desc`, userId, now)
	return list, err
}

// TrustedDel 删掉自己的这几个受信浏览器；别人的 id 不会被删
func (c *ProfileService) TrustedDel(pnctx *pncontext.PnContext, ids []int64) error {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err := pnctx.DB.ExecContext(ctx, "delete from db_sys_trusted where user_id=$1 and id = any($2)", pnctx.UserId(), pg.Array(ids))
	return err
}
