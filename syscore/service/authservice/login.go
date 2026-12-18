// 文件职责：普通用户（db_sys_users）登录核对核心逻辑，供网页用户登录（sysauth/login_controller.go）
// 与其他需要按用户账号口令认证的业务服务共用，确保全平台用户口令校验与限流规则唯一。
// 并发安全：依赖内存限流表（login_guard.go，内部互斥锁保护）与线程安全的 *sqlx.DB；口令校验支持 bcrypt 与存量 MD5 自动原地升级。
package authservice

import (
	"context"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"
)

const userLoginDBTimeout = 15 * time.Second

// CheckLogin 核对一次用户登录：account 是手机号、邮箱或用户名称，password 是登录密码三重 MD5 之后的值，ip 是来源地址（不带端口）。
// 用户登录的接口（sysauth 的 LoginCont.Page_Login）用它；上层业务模块不经网页、需要拿账号口令认出是哪个用户时也可直接调它，规矩只有这一份。依次：
//
//	失败次数限制（见 login_guard.go）：这个账号或者这个来源地址锁着，回 -10041，不往下验
//	账号和密码：没有这个账号、密码不对、这个账号还没设过密码，回的都是 -10040，不让人借此探出账号存不存在
//	          口令兼容服务端 bcrypt 慢哈希与升级前的 32 位 MD5（校验通过且账号正常时自动原地升级为 bcrypt）
//	状态（密码对了才看：不知道密码的人探不出账号是在审核还是冻结了）：待审核 -10042，冻结 -10032，注销 -10043
//	权限：他的角色（只认启用的）合起来在用户菜单里一项权限都没有，回 -10044
//
// 核对通过时 code 是 0，返回这个用户和他在用户菜单里的权限键；不通过时 code 是上面的错误码（syscore/utils 的响应码）、
// user 是 nil。err 是查库出错。
// CheckLogin 核对一次用户登录（兼容入口：默认按 3×MD5 协议校验）。
// 新客户端或支持双轨口令协议的入口请使用 CheckLoginWithMode。
func CheckLogin(db *sqlx.DB, account, password, ip string) (user *models.SysUser, menuSet []string, code int, err error) {
	return CheckLoginWithMode(db, account, password, ip, utils.PwdModeLegacyMD5)
}

// CheckLoginWithMode 按指定口令协议（plain / md5x3）核对一次用户登录，并在账号正常时自动原地升级存量摘要。
func CheckLoginWithMode(db *sqlx.DB, account, password, ip, pwdMode string) (user *models.SysUser, menuSet []string, code int, err error) {
	now := time.Now()
	acct := strings.ToLower(account)
	limitIP := publicIP(ip)
	ipKey := ""
	if limitIP {
		ipKey = normalizeIPKey(ip)
	}
	// 账号这一边先记成一次失败再往下验（密码对了清掉）：同时来再多请求，一轮里验的也不超过规定的次数；
	// 公网 IPv6 经 normalizeIPKey 归并至 /64 前缀，阻断同网段轮换后缀绕过限制。
	if (limitIP && userIPGuard.blocked(ipKey, now)) || !userAcctGuard.take(acct, now) {
		return nil, nil, utils.Resp_code_loginFail10041, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), userLoginDBTimeout)
	defer cancel()

	if user, err = findUser(ctx, db, account); err != nil {
		return nil, nil, 0, err
	}
	// 库里密码是空串的（新增用户时不设密码）一律登不上：不然直接调接口、密码传空串就对上了；
	// 账号不存在、未设密码或存量 MD5 不匹配时补跑一次慢哈希空转，平衡耗时防账号枚举侧信道。
	pwdOK, needUpgrade, downgradeRejected := false, false, false
	if user != nil && user.Password != "" {
		pwdOK, needUpgrade, downgradeRejected = utils.VerifyPasswordForMode(user.Password, password, pwdMode)
	}
	if downgradeRejected {
		return nil, nil, utils.Resp_code_loginFail10040, nil
	}
	if !pwdOK {
		if user == nil || !utils.IsModernHash(user.Password) {
			utils.VerifyDummyPassword(password)
		}
		if limitIP {
			userIPGuard.take(ipKey, now) // 给这个地址（IPv6 按 /64 归并）记一次失败
		}
		return nil, nil, utils.Resp_code_loginFail10040, nil
	}
	userAcctGuard.reset(acct)

	switch user.Status {
	case 1:
	case 0:
		return nil, nil, utils.Resp_code_loginFail10042, nil
	case 2:
		return nil, nil, utils.Resp_code_loginFail10032, nil
	default: // 3 注销；认不出的状态也不让登
		return nil, nil, utils.Resp_code_loginFail10043, nil
	}

	// 存量摘要核对通过且账号正常，按协议原地升级（plain 升级为 Argon2id，兼容模式升级为 bcrypt；失败只记日志，不阻断本次登录）
	if needUpgrade {
		if upgraded, herr := utils.HashPasswordForMode(password, pwdMode); herr == nil {
			if _, uerr := db.ExecContext(ctx, "UPDATE db_sys_users SET password=$1 WHERE user_id=$2 AND deleted_at IS NULL", upgraded, user.UserId); uerr != nil {
				log.Warnf("原地升级用户登录密码摘要失败 user_id=%s: %v", user.UserId, uerr)
			} else {
				user.Password = upgraded
			}
		}
	}

	if menuSet, err = userMenuSet(ctx, db, user.Roles); err != nil {
		return nil, nil, 0, err
	}
	if len(menuSet) == 0 {
		return nil, nil, utils.Resp_code_loginFail10044, nil
	}
	return user, menuSet, 0, nil
}

// findUser 按登录时填的账号找一个没删除的用户。先按手机号、邮箱找（填的转成小写以后和邮箱一样的也算：邮箱一般存成小写），
// 都没对上再按用户名称找，名称要一字不差。
// 手机号、邮箱排在前面：用户名称不唯一，也可能恰好写成了别人的手机号、邮箱，不能让它挡住别人用手机号、邮箱登录。
// 用户编号不在里面：它是 1、2、3 这样的顺序号，拿来登录等于让人挨个试。
// 找不到返回 nil。对上不止一个人时（两个人同名，两个人的邮箱只差大小写，一个人的手机号填成了另一个人的邮箱）也返回 nil、
// 记一条日志：分不清是谁就不让登，这几个人改用别的方式登录。
func findUser(ctx context.Context, db *sqlx.DB, account string) (*models.SysUser, error) {
	by := "手机号或邮箱"
	list, err := findUsers(ctx, db, "(phone <> '' and phone=$1) or (email <> '' and (email=$1 or email=$2))", account, strings.ToLower(account))
	if err == nil && len(list) == 0 {
		by = "用户名称"
		list, err = findUsers(ctx, db, "name <> '' and name=$1", account)
	}
	if err != nil {
		return nil, err
	}
	switch len(list) {
	case 0:
		return nil, nil
	case 1:
		return &list[0], nil
	}
	// 只记编号，不记填的账号
	log.Warnf("用户登录：填的%s对上了不止一个用户（编号 %s、%s），没让登录", by, list[0].UserId, list[1].UserId)
	return nil, nil
}

// findUsers 按条件 cond 找没删除的用户，最多取两个（够分清是不是只有一个）。cond 只是上面写死的两种，值一律走参数
func findUsers(ctx context.Context, db *sqlx.DB, cond string, args ...any) ([]models.SysUser, error) {
	var list []models.SysUser
	err := db.SelectContext(ctx, &list, "select user_id, name, avatar, password, roles, status from db_sys_users where ("+cond+
		") and deleted_at is null limit 2", args...)
	return list, err
}

// userMenuSet 这几个角色合起来的用户菜单权限：只认启用的角色（和管理员登录一样），只留用户菜单（menu_class 1）里有的权限键。
// 角色里勾了管理菜单的权限键不带进令牌：用户的令牌里只有用户菜单的东西。一个都没有返回空的
func userMenuSet(ctx context.Context, db *sqlx.DB, roles database.StringArray) ([]string, error) {
	menuSet := database.StringArray{}
	err := db.GetContext(ctx, &menuSet, `select coalesce(array_agg(distinct k order by k), '{}') from db_sys_role r, unnest(r.menuset) as k
		where r.code = any($1) and r.status = 1 and k in (select name from db_sys_menus where menu_class = $2)`,
		roles, sysmodels.MenuClassUser)
	return menuSet, err
}
