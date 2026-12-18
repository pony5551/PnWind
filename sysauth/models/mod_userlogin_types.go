package models

import (
	coremodels "github.com/pony5551/PnWind/syscore/models"
)

// 用户登录用的结构：「用户管理」里的用户（db_sys_users）。管理员登录的在 mod_auth_types.go

// LoginForm 用户登录的表单：「用户管理」里的用户（db_sys_users）用手机号、邮箱或用户名称加登录密码登录
type LoginForm struct {
	Account  string `json:"account"  validate:"required,max=128"         label:"账号" trim:"true"` // 手机号、邮箱或用户名称；用户编号不能拿来登录
	Password string `json:"password" validate:"required,max=255"         label:"密码"`             // plain 模式为明文，兼容模式为三重 MD5
	PwdMode  string `json:"pwd_mode" validate:"omitempty,oneof=plain md5x3" label:"口令协议"`
}

// SysUser 登录用到的用户信息（类型别名指向 syscore/models.SysUser，保持完全兼容）。
type SysUser = coremodels.SysUser
