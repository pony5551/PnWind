package sysauth

import (
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jackc/pgx/v5"
)

// ProfileService 个人中心的服务：每个方法只碰当前登录的人（pnctx.UserId()）自己的数据
type ProfileService struct {
	pageservice.PageService
}

// ProfileAccount 改两步验证之前要看的：用户名（拼验证器的地址）、来源（外部账号不能改）、现在的密钥
type ProfileAccount struct {
	Username   string `db:"username"`
	AuthSrc    string `db:"auth_src"`
	TotpSecret string `db:"totp_secret"`
}

// ProfilePasswordAccount 管理员自助改密前需核对的最小字段集：身份来源与当前登录密码摘要。
type ProfilePasswordAccount struct {
	AuthSrc  string `db:"auth_src"`
	Password string `db:"password"`
}

// Get 自己的资料
func (c *ProfileService) Get(pnctx *pncontext.PnContext) (p models.Profile, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return database.Get[models.Profile](ctx, pnctx.DB, `select user_id, username, real_name, avatar, email, phone, remark, auth_src,
		totp_secret <> '' as totp_on, password2 <> '' as has_password2
		from db_sys_admin where user_id=$1 and deleted_at is null`, pnctx.UserId())
}

// Edit 更新当前登录管理员本人的昵称（real_name）与简介（remark）；账号不存在或已删除返回 false。
func (c *ProfileService) Edit(pnctx *pncontext.PnContext, realName, remark string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx,
		"UPDATE db_sys_admin SET real_name=$1, remark=$2 WHERE user_id=$3 AND deleted_at IS NULL",
		realName, remark, pnctx.UserId())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// SetAvatar 更新当前登录管理员本人的头像（调用方须先经 utils.ValidateAvatar 校验）；账号不存在或已删除返回 false。
func (c *ProfileService) SetAvatar(pnctx *pncontext.PnContext, avatar string) (bool, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx,
		"UPDATE db_sys_admin SET avatar=$1 WHERE user_id=$2 AND deleted_at IS NULL",
		avatar, pnctx.UserId())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// Logs 分页读取当前登录管理员本人的安全与操作日志（db_sys_logopt，强制限定 user_type=1 且 user_id=当前管理员）。
func (c *ProfileService) Logs(pnctx *pncontext.PnContext, params models.ProfileLogSearchParams) (models.ProfileLogPage, error) {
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
	userId := pnctx.UserId()

	out := models.ProfileLogPage{
		List:        []models.ProfileLogItem{},
		PageSize:    size,
		CurrentPage: page,
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	logutils.Flush(ctx)
	total, err := database.GetScalar[int64](ctx, pnctx.DB,
		"SELECT COUNT(*) FROM db_sys_logopt WHERE user_type=$1 AND user_id=$2",
		sysmodels.UserTypeAdmin, userId)
	if err != nil {
		return out, err
	}
	out.Total = total
	if out.Total == 0 {
		return out, nil
	}
	list, err := database.Select[models.ProfileLogItem](ctx, pnctx.DB,
		`SELECT id, type, events, details, ip, created_at
		 FROM db_sys_logopt
		 WHERE user_type=$1 AND user_id=$2
		 ORDER BY id DESC LIMIT $3 OFFSET $4`,
		sysmodels.UserTypeAdmin, userId, size, offset)
	if err != nil {
		return out, err
	}
	out.List = list
	return out, nil
}

// Account 自己的用户名、来源、两步验证密钥
func (c *ProfileService) Account(pnctx *pncontext.PnContext) (a ProfileAccount, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return database.Get[ProfileAccount](ctx, pnctx.DB, "select username, auth_src, totp_secret from db_sys_admin where user_id=$1 and deleted_at is null", pnctx.UserId())
}

// PasswordAccount 读取当前登录管理员的身份来源与当前登录密码摘要；账号不存在或已逻辑删除返回 pgx.ErrNoRows。
func (c *ProfileService) PasswordAccount(pnctx *pncontext.PnContext) (a ProfilePasswordAccount, err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return database.Get[ProfilePasswordAccount](ctx, pnctx.DB,
		"SELECT auth_src, password FROM db_sys_admin WHERE user_id=$1 AND deleted_at IS NULL",
		pnctx.UserId())
}

// SetPassword 在单事务内按 CAS 条件更新当前登录管理员的登录密码和/或二次密码：
//   - 仅当库内仍为本地账号（auth_src=”）、未删除且当前登录密码摘要仍等于 oldStored 时才更新，防止并发重置覆写；
//   - 仅当本次确实修改了登录密码（newPwdHash 非空）时，同步将 must_change_pwd 置为 false 并清空本人全部 db_sys_trusted 受信浏览器；
//   - 仅修改二次密码（newPwdHash 为空）时，保留 must_change_pwd 与 db_sys_trusted 不变；
//   - 不删除当前在线令牌（db_sys_tokenlist），改完后本人当前登录态继续有效。
func (c *ProfileService) SetPassword(pnctx *pncontext.PnContext, oldStored, newPwdHash, newPwd2Hash string) (bool, error) {
	userId := pnctx.UserId()
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	updated := false
	err := pnctx.Tx(func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE db_sys_admin
			SET password        = COALESCE(NULLIF($1, ''), password),
			    password2       = COALESCE(NULLIF($2, ''), password2),
			    must_change_pwd = CASE WHEN $1 <> '' THEN false ELSE must_change_pwd END
			WHERE user_id = $3
			  AND auth_src = ''
			  AND password = $4
			  AND deleted_at IS NULL`, newPwdHash, newPwd2Hash, userId, oldStored)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		updated = true
		if newPwdHash != "" {
			if _, err := tx.Exec(ctx, "DELETE FROM db_sys_trusted WHERE user_id=$1", userId); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return updated, nil
}

// EnableTotp 存上两步验证的密钥（若配置了 DataEncKey 则经 AES-256-GCM 绑定 user_id 信封加密落库）。
// 只在本地账号、而且还没开的时候存：已经开了的要先关（关要验现在的验证码），
// 不然拿到一次登录状态的人能不知道原来的密钥就把它换掉。返回 false 是没存（已经开了，或者是外部账号）
func (c *ProfileService) EnableTotp(pnctx *pncontext.PnContext, secret string) (bool, error) {
	stored, err := authservice.EncryptTotpSecret(pnctx.UserId(), secret)
	if err != nil {
		return false, err
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	tag, err := pnctx.DB.Exec(ctx, "update db_sys_admin set totp_secret=$1 where user_id=$2 and auth_src='' and totp_secret=''", stored, pnctx.UserId())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// DisableTotp 关两步验证，同时删掉自己全部的受信浏览器（以后再开，原来信任过的浏览器也要重新验）。
// 只在密钥还是验证码对上的那一个时才关
func (c *ProfileService) DisableTotp(pnctx *pncontext.PnContext, secret string) error {
	userId := pnctx.UserId()
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	return pnctx.Tx(func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "update db_sys_admin set totp_secret='' where user_id=$1 and totp_secret=$2", userId, secret); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "delete from db_sys_trusted where user_id=$1", userId)
		return err
	})
}

// TrustedList 自己没过期的受信浏览器，最近用过的在前；顺手删掉自己已经过期的
func (c *ProfileService) TrustedList(pnctx *pncontext.PnContext) ([]models.Trusted, error) {
	userId, now := pnctx.UserId(), time.Now()
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if _, err := pnctx.DB.Exec(ctx, "delete from db_sys_trusted where user_id=$1 and expires_at <= $2", userId, now); err != nil {
		return nil, err
	}
	return database.Select[models.Trusted](ctx, pnctx.DB, `select id, name, ip, created_at, last_used_at, expires_at from db_sys_trusted
		where user_id=$1 and expires_at > $2 order by last_used_at desc`, userId, now)
}

// TrustedDel 删掉自己的这几个受信浏览器；别人的 id 不会被删
func (c *ProfileService) TrustedDel(pnctx *pncontext.PnContext, ids []int64) error {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err := pnctx.DB.Exec(ctx, "delete from db_sys_trusted where user_id=$1 and id = any($2)", pnctx.UserId(), database.Array(ids))
	return err
}
