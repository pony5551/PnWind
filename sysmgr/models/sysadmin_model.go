package models

import (
	"time"

	"github.com/pony5551/PnWind/core/database"
)

// SysAdmin 管理员（对应 db_sys_admin 表）。接口里的字段名和列名一样
type SysAdmin struct {
	Id        int64                `db:"id"         json:"id"`
	UserId    string               `db:"user_id"    json:"user_id"`
	Username  string               `db:"username"   json:"username"`
	RealName  string               `db:"real_name"  json:"real_name"`
	Gender    int16                `db:"gender"     json:"gender"`
	Avatar    string               `db:"avatar"     json:"avatar"`
	DeptId    int64                `db:"dept_id"    json:"dept_id"`
	Roles     database.StringArray `db:"roles"      json:"roles"`
	Phone     string               `db:"phone"      json:"phone"`
	Email     string               `db:"email"      json:"email"`
	Status    int                  `db:"status"     json:"status"`
	Remark    string               `db:"remark"     json:"remark"`
	AuthSrc   string               `db:"auth_src"   json:"auth_src"` // 账号来源：空串本地，ldap/oidc 外部登录
	TotpOn    bool                 `db:"totp_on"    json:"totp_on"`  // 是否已开启两步验证（totp_secret <> ''，绝不返回明文密钥）
	CreatedAt time.Time            `db:"created_at" json:"created_at"`
	DeletedAt *time.Time           `db:"deleted_at" json:"deleted_at"` // 删除时间，没有删除时是 null
}

// SysAdminForm 管理员新增/修改表单（gender 兼容前端 -1=未设置、0=男、1=女）
type SysAdminForm struct {
	Id       int64                `db:"id"        json:"id"`
	Username string               `db:"username"  json:"username"  validate:"required,min=2,max=64"   label:"用户名称" trim:"true"`
	RealName string               `db:"real_name" json:"real_name" validate:"omitempty,max=64"        label:"真实姓名"`
	Password string               `db:"password"  json:"password"  validate:"omitempty,min=6,max=128" label:"密码"`
	Gender   int16                `db:"gender"    json:"gender"    validate:"oneof=-1 0 1 2"          label:"性别"`
	DeptId   int64                `db:"dept_id"   json:"dept_id"   validate:"gte=0"                   label:"所属部门"`
	Phone    string               `db:"phone"     json:"phone"     validate:"omitempty,max=20"        label:"手机号"`
	Email    string               `db:"email"     json:"email"     validate:"omitempty,email,max=128" label:"邮箱"`
	Status   int                  `db:"status"    json:"status"    validate:"oneof=-1 0 1"            label:"状态"`
	Roles    database.StringArray `db:"roles"     json:"roles"`
	Avatar   string               `db:"avatar"    json:"avatar"    validate:"omitempty,max=204800"    label:"头像"`
	Remark   string               `db:"remark"    json:"remark"    validate:"omitempty,max=2000"      label:"备注"`
}

// SysAdminSwitchForm 切换管理员启用/停用状态强类型表单（仅允许 0=停用 / 1=启用；使用指针避免漏传 status 时默认为 0 误停用）
type SysAdminSwitchForm struct {
	Id     int64 `json:"id"     validate:"required,gt=0"      label:"管理员ID"`
	Status *int  `json:"status" validate:"required,oneof=0 1" label:"状态"`
}

// SysAdminResetPwdForm 重置管理员登录密码/二次密码强类型表单
type SysAdminResetPwdForm struct {
	Id      int64  `json:"id"       validate:"required,gt=0"           label:"管理员ID"`
	NewPwd  string `json:"new_pwd"  validate:"omitempty,min=6,max=128" label:"登录密码"`
	NewPwd2 string `json:"new_pwd2" validate:"omitempty,min=6,max=128" label:"二次密码"`
}

// SysAdminResetTotpForm 重置管理员两步验证强类型表单
type SysAdminResetTotpForm struct {
	Id int64 `json:"id" validate:"required,gt=0" label:"管理员ID"`
}

// SysAdminAvatarForm 保存管理员头像强类型表单（上限 200KB）
type SysAdminAvatarForm struct {
	Id     int64  `json:"id"     validate:"required,gt=0"      label:"管理员ID"`
	Avatar string `json:"avatar" validate:"omitempty,max=204800" label:"头像"`
}

// SysAdminRoleSaveForm 分配管理员角色强类型表单
type SysAdminRoleSaveForm struct {
	Id    int64    `json:"id"    validate:"required,gt=0"        label:"管理员ID"`
	Roles []string `json:"roles" validate:"max=50,dive,required" label:"角色列表"`
}

// ParentIdForm 角色下拉过滤参数（管理员管理页、用户管理页共用）
type ParentIdForm struct {
	ParentId int64 `json:"parent_id" validate:"gte=0" label:"上级角色ID"`
}

// SysAdminSearchParams 管理员列表搜索参数
type SysAdminSearchParams struct {
	Username string `json:"username"`
	Phone    string `json:"phone"`
	Status   string `json:"status" validate:"omitempty,oneof=0 1" label:"状态"` // "" 全部 / "0" 停用 / "1" 启用
	DeptId   int64  `json:"dept_id"`                                          // 0 = 不过滤，>0 = 按部门过滤
	PageParams
}
