package models

import "time"

// MyProfile 用户的个人中心看到的自己的资料（db_sys_users 的一部分列）。接口里的字段名和列名一样
type MyProfile struct {
	UserId      string     `db:"user_id"       json:"user_id"`
	Name        string     `db:"name"          json:"name"`
	Avatar      string     `db:"avatar"        json:"avatar"`
	Type        int16      `db:"type"          json:"type"` // 1 个人，2 个体户，3 企业
	Email       string     `db:"email"         json:"email"`
	Phone       string     `db:"phone"         json:"phone"`
	Remark      string     `db:"remark"        json:"remark"`
	LastLoginIp string     `db:"last_login_ip" json:"last_login_ip"`
	LastLoginAt *time.Time `db:"last_login_at" json:"last_login_at"`
	CreatedAt   time.Time  `db:"created_at"    json:"created_at"`
}

// MyProfileEditForm 普通用户修改本人资料表单（仅更新名称/昵称与简介，不含邮箱与手机号）。
type MyProfileEditForm struct {
	Name   string `json:"name"   validate:"required,max=128"   label:"昵称" trim:"true"`
	Remark string `json:"remark" validate:"omitempty,max=2000" label:"简介"`
}

// MyProfileAvatarForm 普通用户更新本人头像表单（仅允许位图 base64 Data URI 或站内安全图片路径，上限 200KB）。
type MyProfileAvatarForm struct {
	Avatar string `json:"avatar" validate:"required,max=204800" label:"头像"`
}

// MyProfileLogSearchParams 普通用户个人安全日志分页查询参数。
type MyProfileLogSearchParams struct {
	CurrentPage int64 `json:"currentPage" default:"1"  validate:"gte=0,lte=100000" label:"当前页码"`
	PageSize    int64 `json:"pageSize"    default:"10" validate:"gte=0,lte=100"    label:"每页条数"`
}

// MyProfileLogItem 普通用户本人安全/操作日志展示项（来自 db_sys_logopt，仅返回非敏感展示字段）。
type MyProfileLogItem struct {
	Id        int64     `db:"id"         json:"id"`
	Type      string    `db:"type"       json:"type"`
	Events    string    `db:"events"     json:"events"`
	Details   string    `db:"details"    json:"details"`
	Ip        string    `db:"ip"         json:"ip"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// MyProfileLogPage 普通用户本人安全/操作日志分页结果。
type MyProfileLogPage struct {
	List        []MyProfileLogItem `json:"list"`
	Total       int64              `json:"total"`
	PageSize    int64              `json:"pageSize"`
	CurrentPage int64              `json:"currentPage"`
}

// MyPasswordForm 用户改自己的登录密码：支持双轨口令协议（plain 明文 / 兼容 3×MD5），具体格式与复杂度由控制器按 X-Pwd-Mode 校验。
// 字段名带 password：操作日志里记成 ***（见 syscore/logutils）
type MyPasswordForm struct {
	OldPassword string `json:"old_password" validate:"required,max=255"                         label:"原密码"`
	NewPassword string `json:"new_password" validate:"required,min=6,max=255,nefield=OldPassword" label:"新密码" msg:"新密码的格式不对，或者和原密码一样"`
	PwdMode     string `json:"pwd_mode"     validate:"omitempty,oneof=plain md5x3"              label:"口令协议"`
}
