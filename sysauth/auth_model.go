package sysauth

import (
	"github.com/pony5551/PnWind/core/database"
)

// SysAdmin 登录用到的管理员信息（db_sys_admin 表的一部分列）
type SysAdmin struct {
	UserId     string               `db:"user_id"`
	Username   string               `db:"username"`
	Password   string               `db:"password"`
	Password2  string               `db:"password2"` // 二次密码；空串表示没有单独设置，等同登录密码
	Avatar     string               `db:"avatar"`
	Roles      database.StringArray `db:"roles"`
	Status     int                  `db:"status"`      // 1 启用，0 停用，-1 禁用，-2 冻结
	TotpSecret string               `db:"totp_secret"` // 两步验证的密钥；空串表示没有开
	AuthSrc    string               `db:"auth_src"`    // 账号的来源：空串本地，ldap、oidc
}

// adminCols 读 SysAdmin 用的列，本地登录和外部登录查的是同一组
const adminCols = "user_id, username, password, password2, avatar, roles, status, totp_secret, auth_src"
