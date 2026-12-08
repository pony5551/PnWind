// 文件职责：管理员个人中心（/sysauth/profile）的请求表单与响应结构定义，
// 覆盖管理员基础资料、TOTP 两步验证启停表单及受信浏览器展示项（对应 db_sys_admin 与 db_sys_trusted 表）。
package models

import "time"

// Profile 个人中心看到的自己的资料（db_sys_admin 的一部分列）。接口里的字段名和列名一样
type Profile struct {
	UserId   string `db:"user_id"   json:"user_id"`
	Username string `db:"username"  json:"username"`
	RealName string `db:"real_name" json:"real_name"`
	Email    string `db:"email"     json:"email"`
	Phone    string `db:"phone"     json:"phone"`
	AuthSrc  string `db:"auth_src"  json:"auth_src"` // 空串本地，ldap、oidc 是外部账号
	TotpOn   bool   `db:"totp_on"   json:"totp_on"`  // 开没开两步验证；密钥本身不回给前端
}

// TotpEnableForm 开两步验证：totpsetup 给的密钥，和验证器按它算出来的验证码
type TotpEnableForm struct {
	Secret string `json:"secret" validate:"required,len=32" label:"密钥" trim:"true"`  // totpsetup 生成的 32 位 Base32 密钥
	Code   string `json:"code"   validate:"required"        label:"验证码" trim:"true"` // 验证器实时生成的动态验证码
}

// TotpCodeForm 关两步验证：现在的验证码
type TotpCodeForm struct {
	Code string `json:"code" validate:"required" label:"验证码" trim:"true"` // 当前已启用 TOTP 密钥对应的动态验证码
}

// Trusted 一个受信浏览器（db_sys_trusted 表，不含 token_hash）
type Trusted struct {
	Id         int64     `db:"id"           json:"id"`           // 受信记录主键
	Name       string    `db:"name"         json:"name"`         // 浏览器/设备展示名称
	Ip         string    `db:"ip"           json:"ip"`           // 登记受信时的客户端来源 IP
	CreatedAt  time.Time `db:"created_at"   json:"created_at"`   // 首次登记受信时间
	LastUsedAt time.Time `db:"last_used_at" json:"last_used_at"` // 最近一次凭受信 Cookie 免验登录时间
	ExpiresAt  time.Time `db:"expires_at"   json:"expires_at"`   // 受信有效期截止时间
}
