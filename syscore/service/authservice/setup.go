// Package authservice 登录的核心：外部登录（LDAP、OIDC）的配置（插件的 Setup 从配置文件读）、和 LDAP 服务器、
// OIDC 身份提供方打交道、认出是谁（ExtUser）；两步验证（totp.go）；受信浏览器在库里的登记（trusted.go）；
// 管理员与普通用户登录的核对及失败次数限制（admin_login_guard.go、login.go、login_guard.go）。
// 不碰 HTTP（fiber 只出现在插件 Setup 的参数上）：登录页（sysauth）管 cookie、跳转、回调之后的票，
// 外部账号落到管理员表里也在那里（ExtAccount）。
//
// 外部登录：LDAP（登录页上选 LDAP，用户名口令拿去 LDAP 验）和 OIDC（跳到身份提供方登录再回来）。
// 外部账号第一次登录时在管理员表里建一行（auth_src、ext_id 记着它是谁），之后按 (auth_src, ext_id) 找到这一行，
// 角色、权限、令牌、"一个账号只能有一处登录"都和本地账号一样走；不能用本地口令登录，也不走两步验证（由身份提供方管）。
package authservice

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/middleware"
)

// 两种外部登录的配置：Setup 从配置文件读入，之后只读。登录页据此决定显示哪些入口、给外部账号什么角色
var (
	LdapConf LdapConfig
	OidcConf OidcConfig
)

// ExtUser 外部认证通过之后，要落到管理员表里的那个人
type ExtUser struct {
	Src      string // 来源：ldap、oidc，就是 auth_src 列，也是 user_id 的前缀、重名时用户名的后缀
	ExtId    string // 外部的标识：LDAP 的 DN、OIDC 的 sub，就是 ext_id 列
	Username string // 第一次登录时建的用户名：LDAP 的登录名，OIDC 的 preferred_username（没有就用 email）
	RealName string // 姓名、邮箱：每次登录用外部给的更新，外部没给的不动
	Email    string
	Admin    bool // 按配置算出来是不是管理员：第一次登录时据此取 AdminRoles 或 UserRoles，之后角色不动
}

// Plugin 登录的核心这个服务插件，放在 main.go 的服务清单里：Boot 在开始接收连接之前调它的 Setup（见 core/service）
type Plugin struct{}

// Setup 读配置文件里的 Ldap、Oidc 两节，装上两种外部登录（默认都不启用）。
// 启用了而配置不全、角色编码在角色表里没有、OIDC 取不到身份提供方的信息，都记日志、返回错误，Boot 据此不启动。app 用不到
func (Plugin) Setup(_ *fiber.App, args ...interface{}) error {
	db, err := core.GConfig.GetMainDB()
	if err != nil {
		log.Errorln("登录的核心取主库出错:", err)
		return err
	}
	var l LdapConfig
	var o OidcConfig
	config := core.GConfig.Conf
	if err = errors.Join(config.UnmarshalKey("Ldap", &l), config.UnmarshalKey("Oidc", &o)); err != nil {
		log.Errorln("配置文件里的 Ldap、Oidc 两节出错:", err)
		return err
	}
	if err = load(db, l, o); err != nil {
		log.Errorln("外部登录配置出错:", err)
		return err
	}
	// 登记后台基础运维任务：
	//   1. 每日清理过期受信浏览器记录，防止 db_sys_trusted 过期行无限累积；
	//   2. 每 5 分钟按 idx_sys_tokenlist_created_at 索引清理过期登录令牌，避免登录热路径全表删行；
	//   3. 启动有界异步操作日志批量写入协程（优雅停机自动排空），降低常规请求写盘 P99 延迟。
	if core.GConfig.Tasks != nil {
		if err = core.GConfig.Tasks.AddTask(pntask.NewTask("清理过期受信浏览器", "0 15 3 * * *", func(ctx context.Context) error {
			n, perr := PurgeExpiredTrusted(ctx, db)
			if perr != nil {
				log.Errorln("清理过期受信浏览器出错:", perr)
				return perr
			}
			if n > 0 {
				log.Printf("清理了 %d 条过期的受信浏览器记录", n)
			}
			return nil
		})); err != nil {
			log.Errorln("登记清理过期受信浏览器任务出错:", err)
			return err
		}
		if err = core.GConfig.Tasks.AddTask(pntask.NewTask("清理过期登录令牌", "0 */5 * * * *", func(ctx context.Context) error {
			n, perr := middleware.PurgeExpiredTokens(ctx, db)
			if perr != nil {
				log.Errorln("清理过期登录令牌出错:", perr)
				return perr
			}
			if n > 0 {
				log.Printf("清理了 %d 条过期的登录令牌记录", n)
			}
			return nil
		})); err != nil {
			log.Errorln("登记清理过期登录令牌任务出错:", err)
			return err
		}
		if err = logutils.StartAsyncWriter(core.GConfig.Tasks); err != nil {
			log.Errorln("启动异步操作日志写入协程出错:", err)
			return err
		}
	}
	return nil
}

// load 核对两种外部登录的配置，都对了才装上
func load(db *sqlx.DB, l LdapConfig, o OidcConfig) error {
	if l.Enabled {
		if err := l.check(); err != nil {
			return err
		}
		if err := checkRoles(db, "Ldap", l.AdminRoles, l.UserRoles); err != nil {
			return err
		}
	}
	if o.Enabled {
		if err := o.check(); err != nil {
			return err
		}
		if err := checkRoles(db, "Oidc", o.AdminRoles, o.UserRoles); err != nil {
			return err
		}
		if err := oidcSetup(o); err != nil {
			return err
		}
	}
	LdapConf, OidcConf = l, o
	return nil
}

// checkRoles 外部账号第一次登录时给的角色：两组都不能是空的（没有角色的账号登录不了），编码都要在角色表里
func checkRoles(db *sqlx.DB, section string, adminRoles, userRoles []string) error {
	if len(adminRoles) == 0 || len(userRoles) == 0 {
		return fmt.Errorf("配置文件里的 %s.AdminRoles、%s.UserRoles 不能是空的：外部账号第一次登录时按它们给角色", section, section)
	}
	all := slices.Concat(adminRoles, userRoles)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var found []string
	if err := db.SelectContext(ctx, &found, "select code from db_sys_role where code = any($1)", database.Array(all)); err != nil {
		return fmt.Errorf("查 %s 配置里的角色: %w", section, err)
	}
	for _, code := range all {
		if !slices.Contains(found, code) {
			return fmt.Errorf("配置文件里 %s 的角色编码 %q 在角色表（db_sys_role）里没有", section, code)
		}
	}
	return nil
}

// containsFold list 里有没有和 s 一样的（不分大小写）；s 是空串时算没有
func containsFold(list []string, s string) bool {
	return s != "" && slices.ContainsFunc(list, func(v string) bool { return strings.EqualFold(v, s) })
}

// Clip 外部给的姓名、邮箱、用户名截到列放得下的长度（按字符），太长的不至于让登录失败
func Clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// RandToken n 字节随机数的 base64url（不带填充）：受信浏览器的 cookie、OIDC 的 state、nonce、票、给 state 签名的密钥都用它
// （票在登录页，sysauth 也用这一个）。
// crypto/rand.Read 从 Go 1.24 起不会返回错误（系统取不到随机数时直接让进程崩溃），所以这里不处理错误。
func RandToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
