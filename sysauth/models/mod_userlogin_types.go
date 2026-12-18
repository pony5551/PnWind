package models

import (
	"github.com/pony5551/PnWind/core/database"
)

// 用户登录用的结构：「用户管理」里的用户（db_sys_users）。管理员登录的在 mod_auth_types.go

// LoginForm 用户登录的表单：「用户管理」里的用户（db_sys_users）用手机号、邮箱或用户名称加登录密码登录
type LoginForm struct {
	Account  string `json:"account"  validate:"required,max=128"         label:"账号" trim:"true"` // 手机号、邮箱或用户名称；用户编号不能拿来登录
	Password string `json:"password" validate:"required,max=255"         label:"密码"`             // plain 模式为明文，兼容模式为三重 MD5
	PwdMode  string `json:"pwd_mode" validate:"omitempty,oneof=plain md5x3" label:"口令协议"`
}

// SysUser 登录用到的用户信息（db_sys_users 表的一部分列）
type SysUser struct {
	UserId   string               `db:"user_id"`
	Name     string               `db:"name"`
	Avatar   string               `db:"avatar"`
	Password string               `db:"password"` // bcrypt 慢哈希或升级前的 32 位 MD5；空串表示未设密码，登不上
	Roles    database.StringArray `db:"roles"`
	Status   int16                `db:"status"` // 0 待审核，1 正常，2 冻结，3 注销
}
