package models

import "time"

// MyProfile 用户的个人中心看到的自己的资料（db_sys_users 的一部分列）。接口里的字段名和列名一样
type MyProfile struct {
	UserId      string     `db:"user_id"       json:"user_id"`
	Name        string     `db:"name"          json:"name"`
	Type        int16      `db:"type"          json:"type"` // 1 个人，2 个体户，3 企业
	Email       string     `db:"email"         json:"email"`
	Phone       string     `db:"phone"         json:"phone"`
	LastLoginIp string     `db:"last_login_ip" json:"last_login_ip"`
	LastLoginAt *time.Time `db:"last_login_at" json:"last_login_at"`
	CreatedAt   time.Time  `db:"created_at"    json:"created_at"`
}

// MyPasswordForm 用户改自己的登录密码：原密码和新密码，都是前端三重 MD5 之后的值（32 位十六进制），服务端将新密码经 bcrypt 加盐慢哈希入库。
// 字段名带 password：操作日志里记成 ***（见 syscore/logutils）
type MyPasswordForm struct {
	OldPassword string `json:"old_password" validate:"required,max=255"                                label:"原密码"`
	NewPassword string `json:"new_password" validate:"required,len=32,hexadecimal,nefield=OldPassword" label:"新密码" msg:"新密码的格式不对，或者和原密码一样"`
}
