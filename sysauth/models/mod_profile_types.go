// 文件职责：管理员个人中心（/sysauth/profile）的请求表单与响应结构定义，
// 覆盖管理员基础资料、自助修改密码表单、TOTP 两步验证启停表单及受信浏览器展示项（对应 db_sys_admin 与 db_sys_trusted 表）。
package models

import "time"

// Profile 个人中心看到的自己的资料（db_sys_admin 的一部分列）。接口里的字段名和列名一样
type Profile struct {
	UserId       string `db:"user_id"   json:"user_id"`
	Username     string `db:"username"  json:"username"`
	RealName     string `db:"real_name" json:"real_name"`
	Avatar       string `db:"avatar"    json:"avatar"`
	Email        string `db:"email"     json:"email"`
	Phone        string `db:"phone"     json:"phone"`
	Remark       string `db:"remark"    json:"remark"`
	AuthSrc      string `db:"auth_src"      json:"auth_src"`      // 空串本地，ldap、oidc 是外部账号
	TotpOn       bool   `db:"totp_on"       json:"totp_on"`       // 开没开两步验证；密钥本身不回给前端
	HasPassword2 bool   `db:"has_password2" json:"has_password2"` // 是否已单独设置二次密码；空串表示等同登录密码
}

// ProfileEditForm 管理员个人中心修改本人资料表单（仅更新昵称/真实姓名与简介，不修改邮箱与手机号）。
type ProfileEditForm struct {
	RealName string `json:"real_name" validate:"required,max=64"   label:"昵称" trim:"true"`
	Remark   string `json:"remark"    validate:"omitempty,max=2000" label:"简介"`
}

// ProfileAvatarForm 管理员个人中心更新本人头像表单（仅允许位图 base64 Data URI 或站内安全图片路径，上限 200KB）。
type ProfileAvatarForm struct {
	Avatar string `json:"avatar" validate:"required,max=204800" label:"头像"`
}

// ProfileLogSearchParams 管理员个人安全日志分页查询参数。
type ProfileLogSearchParams struct {
	CurrentPage int64 `json:"currentPage" default:"1"  validate:"gte=0,lte=100000" label:"当前页码"`
	PageSize    int64 `json:"pageSize"    default:"10" validate:"gte=0,lte=100"    label:"每页条数"`
}

// ProfileLogItem 管理员本人安全/操作日志展示项（来自 db_sys_logopt，仅返回非敏感展示字段）。
type ProfileLogItem struct {
	Id        int64     `db:"id"         json:"id"`
	Type      string    `db:"type"       json:"type"`
	Events    string    `db:"events"     json:"events"`
	Details   string    `db:"details"    json:"details"`
	Ip        string    `db:"ip"         json:"ip"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// ProfileLogPage 管理员本人安全/操作日志分页结果。
type ProfileLogPage struct {
	List        []ProfileLogItem `json:"list"`
	Total       int64            `json:"total"`
	PageSize    int64            `json:"pageSize"`
	CurrentPage int64            `json:"currentPage"`
}

// ProfilePasswordForm 管理员个人中心自助修改密码请求表单。
// 支持双轨口令协议（plain 明文经 Argon2id 落库 / 兼容 3×MD5 经 bcrypt 落库），具体格式与复杂度由控制器按 X-Pwd-Mode 校验；
// new_password 与 new_password2 至少填写一项（留空表示不修改对应项）；
// 全部字段名均包含 password，自动命中 syscore/logutils 脱敏规则记为 ***。
type ProfilePasswordForm struct {
	OldPassword  string `json:"old_password"  validate:"required,max=255"             label:"原登录密码"`
	NewPassword  string `json:"new_password"  validate:"omitempty,min=6,max=255"      label:"新登录密码"`
	NewPassword2 string `json:"new_password2" validate:"omitempty,min=6,max=255"      label:"新二次密码"`
	PwdMode      string `json:"pwd_mode"      validate:"omitempty,oneof=plain md5x3"  label:"口令协议"`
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
