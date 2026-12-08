package models

import (
	"database/sql"

	"github.com/golang-jwt/jwt/v5"
)

// SecretKey 登录令牌（JWT）的签名密钥，不写在代码里：main.go 启动时从配置文件的 JwtSecret 读入，没有配置就不启动
var SecretKey string

// JwtIssuer JWT 签发者标识（iss），默认 "PnWind"；上层应用可在启动装配（main.go）中按项目名称覆盖，无需修改底座文件。
var JwtIssuer = "PnWind"

type LoginClaims struct {
	jwt.RegisteredClaims
	UserId     string
	UserRoles  []string
	RemoteAddr string
}

type SysMenuAuth struct {
	Id        int64          `db:"id"`
	MenuClass int16          `db:"menu_class"` // 菜单分组：0 管理菜单，1 用户菜单
	Title     sql.NullString `db:"title"`
	PageAct   sql.NullString `db:"pageact"`
	MenuTitle sql.NullString `db:"menutitle"`
	MenuPath  sql.NullString `db:"menupath"`
	Loged     bool           `db:"loged"`
}
