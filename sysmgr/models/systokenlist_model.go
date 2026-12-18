package models

import (
	"time"

	"github.com/pony5551/PnWind/core/database"
)

// SysTokenList 系统Token完整结构（认证中间件使用，对应 db_sys_tokenlist 全部字段）
// user_type: 1=管理员, 2=用户
type SysTokenList struct {
	Id          uint64               `db:"id"`
	TokenId     string               `db:"token_id"`
	UserType    int16                `db:"user_type"`
	UserId      string               `db:"user_id"`
	Roles       database.StringArray `db:"roles"`
	UserMenuSet database.StringArray `db:"menuset"`
	Ip          string               `db:"ip"`
	CreatedAt   time.Time            `db:"created_at"`
	UpdatedAt   time.Time            `db:"updated_at"`
}

// GetUserId / GetUserType / GetRoles 实现 pncontext.TokenInfo 接口
func (t *SysTokenList) GetUserId() string  { return t.UserId }
func (t *SysTokenList) GetUserType() int16 { return t.UserType }
func (t *SysTokenList) GetRoles() []string { return []string(t.Roles) }

// 登录的人是哪一种：令牌表、操作日志的 user_type。两种人各在各的表里，user_id 可能一样，认人要连它一起看
const (
	UserTypeAdmin int16 = 1 // 管理员（db_sys_admin）
	UserTypeUser  int16 = 2 // 用户（db_sys_users）
)

// 菜单分组：菜单表的 menu_class
const (
	MenuClassAdmin int16 = 0 // 管理菜单：管理员登录后用
	MenuClassUser  int16 = 1 // 用户菜单：用户登录后用
)

// MenuClass 这个令牌能用哪个菜单分组：管理员用管理菜单，用户用用户菜单；认不出是哪一种的返回 -1，哪一组都用不了。
// 登录校验、取主菜单都按它：令牌只能用自己那一组的菜单和按钮，角色里勾了另一组的权限键也没用
func (t *SysTokenList) MenuClass() int16 {
	switch t.UserType {
	case UserTypeAdmin:
		return MenuClassAdmin
	case UserTypeUser:
		return MenuClassUser
	}
	return -1
}

// IsSuperAdmin 是不是超级管理员：管理员表里 user_id 是 superadmin 的那个账号，不查个人权限。
// 要连 user_type 一起看：用户表里的人不算
func (t *SysTokenList) IsSuperAdmin() bool {
	return t.UserType == UserTypeAdmin && t.UserId == "superadmin"
}

// UserIdOf 当前登录的用户（用户管理里的用户）的编号，token 传 pnctx.TokenList；登录的不是用户（没有登录信息、是管理员）返回空串。
// 用户菜单的接口用它取"是谁"、据此只碰他自己的数据。登录校验已经保证进得来的只有用户的令牌，这里再认一次类型，
// 不靠那个前提：管理员表和用户表的 user_id 可能一样，把管理员的编号当成用户的编号去查，查到的就是别人的数据
func UserIdOf(token any) string {
	if t, isOk := token.(*SysTokenList); isOk && t != nil && t.UserType == UserTypeUser {
		return t.UserId
	}
	return ""
}

// SysTokenListRow 管理列表查询专用结构（不 SELECT 大字段 menuset）。接口里的字段名和列名一样
// user_type: 1=管理员, 2=用户
type SysTokenListRow struct {
	Id        uint64    `db:"id"         json:"id"`
	TokenId   string    `db:"token_id"   json:"token_id"`
	UserType  int16     `db:"user_type"  json:"user_type"`
	UserId    string    `db:"user_id"    json:"user_id"`
	Ip        string    `db:"ip"         json:"ip"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

// SysTokenListSearchParams Token列表搜索参数
// UserType: 0=不过滤, 1=管理员, 2=用户
// 起止时间（按登录时间筛）要带时区，例如 2026-11-15T00:00:00+08:00：不带时区的话，数据库按它自己的时区去理解，和页面上选的差出几个小时
type SysTokenListSearchParams struct {
	CurrentPage int64  `json:"currentPage" default:"1"  validate:"gte=0,lte=100000" label:"当前页码"`
	PageSize    int64  `json:"pageSize"    default:"20" validate:"gte=0,lte=1000"   label:"每页条数"`
	UserId      string `json:"user_id"`
	UserType    int16  `json:"user_type"`
	Ip          string `json:"ip"`
	StartTime   string `json:"starttime"   validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00" msg:"开始时间要带时区，例如 2026-11-15T00:00:00+08:00"`
	EndTime     string `json:"endtime"     validate:"omitempty,datetime=2006-01-02T15:04:05Z07:00" msg:"结束时间要带时区，例如 2026-11-15T23:59:59+08:00"`
}
