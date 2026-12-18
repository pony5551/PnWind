// Package models 存放 syscore 与上层业务模块共享的平台级基础领域契约类型与常量，
// 彻底切断 syscore 对 sysmgr/models、sysauth/models 的反向依赖，严格保持 core -> syscore -> sys* 单向分层。
package models

import (
	"database/sql"
	"slices"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"

	"github.com/golang-jwt/jwt/v5"
)

// SecretKey 登录令牌（JWT）的主签名密钥，不写在代码里：启动时从配置文件 JwtSecret 或环境变量 PNWIND_JWT_SECRET 读入。
var SecretKey string

// PreviousSecretKey 可选的旧版 JWT 签名密钥（配置项 JwtPreviousSecret / 环境变量 PNWIND_JWT_PREVIOUS_SECRET）。
// 轮换主密钥期间配置旧密钥，签发恒用 SecretKey，验签优先用 SecretKey、签名不匹配时自动回退验签旧密钥，
// 等待一个 TokenLife（默认 72h）过渡后移除旧密钥即可实现零停机、零掉线密钥轮换。
var PreviousSecretKey string

// JwtIssuer JWT 签发者标识（iss），默认 "PnWind"；上层应用可在启动装配（main.go）中按项目名称覆盖。
var JwtIssuer = "PnWind"

// 登录身份通道标识（对应令牌表、操作日志的 user_type）。两种人各在各的表里，user_id 可能相同，识别身份必须同时核对 user_type。
const (
	UserTypeAdmin int16 = 1 // 管理员（db_sys_admin）
	UserTypeUser  int16 = 2 // 用户（db_sys_users）
)

// 菜单分组标识（对应菜单表的 menu_class）。
const (
	MenuClassAdmin int16 = 0 // 管理菜单：管理员登录后使用
	MenuClassUser  int16 = 1 // 用户菜单：普通用户登录后使用
)

// LoginClaims JWT 载荷结构。
type LoginClaims struct {
	jwt.RegisteredClaims
	UserId     string
	UserRoles  []string
	RemoteAddr string
}

// SysMenuAuth 按钮权限元数据（对应 db_sys_menus menu_type=3 与上级页面行联查结果）。
type SysMenuAuth struct {
	Id        int64          `db:"id"`
	MenuClass int16          `db:"menu_class"` // 菜单分组：0 管理菜单，1 用户菜单
	Title     sql.NullString `db:"title"`
	PageAct   sql.NullString `db:"pageact"`
	MenuTitle sql.NullString `db:"menutitle"`
	MenuPath  sql.NullString `db:"menupath"`
	Loged     bool           `db:"loged"`
}

// SysUser 普通用户登录核对最小结构（对应 db_sys_users 登录相关列）。
type SysUser struct {
	UserId   string               `db:"user_id"`
	Name     string               `db:"name"`
	Avatar   string               `db:"avatar"`
	Password string               `db:"password"` // Argon2id/bcrypt 慢哈希或存量 32 位 MD5；空串表示未设密码
	Roles    database.StringArray `db:"roles"`
	Status   int16                `db:"status"` // 0 待审核，1 正常，2 冻结，3 注销
}

// SysConfig 系统参数表扫描结构（对应 db_sys_config）。
type SysConfig struct {
	ConfigId  int64          `db:"config_id"`
	Sort      string         `db:"sort"`
	Key       string         `db:"key"`
	Value     sql.NullString `db:"value"`
	Remark    sql.NullString `db:"remark"`
	Patrn     sql.NullString `db:"patrn"`
	Expansion sql.NullString `db:"expansion"`
}

// PermChecker 是已认证会话主体的扩展权限检查契约，允许热路径会话对象（如 session.Principal）提供 O(1) map 查找。
type PermChecker interface {
	HasPerm(perm string) bool
	MenuSetSlice() []string
}

// DeptAware 是可选携带管理员所属部门 ID 的会话主体契约，供 DataScope 免查 db_sys_admin 直接获取 dept_id。
type DeptAware interface {
	GetDeptID() (int64, bool)
}

// SysTokenList 系统在线令牌完整结构（对应 db_sys_tokenlist 全部字段）。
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

// GetUserId / GetUserType / GetRoles 实现 pncontext.TokenInfo 接口。
func (t *SysTokenList) GetUserId() string  { return t.UserId }
func (t *SysTokenList) GetUserType() int16 { return t.UserType }
func (t *SysTokenList) GetRoles() []string { return t.Roles }

// HasPerm / MenuSetSlice 实现 PermChecker 接口（供非缓存构造的原始 SysTokenList 兼容使用）。
func (t *SysTokenList) HasPerm(perm string) bool {
	if t == nil {
		return false
	}
	return slices.Contains(t.UserMenuSet, perm)
}

func (t *SysTokenList) MenuSetSlice() []string {
	if t == nil {
		return nil
	}
	return t.UserMenuSet
}

// MenuClass 返回该令牌所属菜单分组（管理员 -> 0，用户 -> 1，未知 -> -1）。
func (t *SysTokenList) MenuClass() int16 {
	switch t.UserType {
	case UserTypeAdmin:
		return MenuClassAdmin
	case UserTypeUser:
		return MenuClassUser
	}
	return -1
}

// IsSuperAdmin 判断该令牌是否属于超级管理员（必须同时满足 user_type=1 且 user_id="superadmin"）。
func (t *SysTokenList) IsSuperAdmin() bool {
	return t.UserType == UserTypeAdmin && t.UserId == "superadmin"
}

// TokenProvider 是可提供完整 SysTokenList 快照的会话主体契约（由 *SysTokenList 与 *session.Principal 实现）。
type TokenProvider interface {
	TokenSnapshot() *SysTokenList
}

// TokenSnapshot 返回自身快照，实现 TokenProvider 接口。
func (t *SysTokenList) TokenSnapshot() *SysTokenList { return t }

// TokenOf 从 pnctx.TokenList 提取 *SysTokenList 快照，兼容 *SysTokenList 与 *session.Principal。
func TokenOf(token any) *SysTokenList {
	if token == nil {
		return nil
	}
	switch t := token.(type) {
	case *SysTokenList:
		return t
	case TokenProvider:
		return t.TokenSnapshot()
	}
	return nil
}

// UserIdOf 返回当前登录普通用户（user_type=2）的用户编号；未登录或为管理员时一律返回空串。
// 同时兼容 *SysTokenList、*session.Principal 与任意实现了 pncontext.TokenInfo 的认证主体。
func UserIdOf(token any) string {
	switch t := token.(type) {
	case *SysTokenList:
		if t != nil && t.UserType == UserTypeUser {
			return t.UserId
		}
	case pncontext.TokenInfo:
		if t != nil && t.GetUserType() == UserTypeUser {
			return t.GetUserId()
		}
	}
	return ""
}
