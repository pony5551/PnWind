package sysauth

import (
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
	pg "github.com/lib/pq"
)

type UserAuthCont struct {
	controller.ControllerBase
	SVC UserAuthService
}

func (c *UserAuthCont) setMerge2(set1, set2 []string) []string {
	setList := []string{}
	setList = append(setList, set1...)
	setList = append(setList, set2...)
	setList = util.RemoveRepeatElement(setList)
	return setList
}

// truncateRunes 按 Unicode 字符数截断字符串，避免超长登录名写入 db_sys_logopt.user_id varchar(50) 触发列溢出丢审计日志。
func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

// writeAuthAudit 写入认证安全审计日志（登录成功/失败/锁定/顶号/退出），绝不记录任何明文或哈希口令。
func writeAuthAudit(pnctx *pncontext.PnContext, userID, event, details, ip string) {
	if pnctx == nil || pnctx.DB == nil {
		return
	}
	item := logutils.SysOptLogItem{
		UserType:  1,
		UserId:    truncateRunes(userID, 50),
		Type:      "认证安全",
		Events:    event,
		Details:   details,
		PagePath:  "/web/sysauth/auth",
		PageQuery: logutils.Query(string(pnctx.Request().URI().QueryString())),
		PageForm:  "",
		Ip:        ip,
	}
	_ = logutils.DbInsertLogOpt(pnctx.DB, &item)
}

func (c *UserAuthCont) Page_Login(pnctx *pncontext.PnContext) error {
	db := pnctx.DB
	if pnctx.DB == nil {
		return pnctx.RespErr(utils.Resp_code_loginFail10006, utils.RespCodeEnum(utils.Resp_code_loginFail10006).CodeParse())
	}

	type UserLogindata struct {
		Username  string `json:"username"  xml:"username"  form:"username"  validate:"required,min=1,max=100" label:"用户名" trim:"true"`
		Password  string `json:"password"  xml:"password"  form:"password"  validate:"required,min=1,max=128" label:"密码"`
		Password2 string `json:"password2" validate:"omitempty,max=128"     label:"二次密码"` // 二次密码:这个账号已经在别处登录着才要带,和password一样是三重MD5之后的值
		Code      string `json:"code"      xml:"code"      form:"code"      validate:"omitempty,max=32"`
	}

	uLogindata := new(UserLogindata)
	if err := pnctx.Bind(uLogindata); err != nil {
		return err
	}

	ip := strings.Clone(pnctx.IP()) // 只记地址，不带端口；和鉴权中间件、created_ip 同源

	// 1. 防爆破限流与锁定检查（按 IP + 账号双维度）
	if locked, retryAfter, reason := defaultLoginGuard.Check(ip, uLogindata.Username); locked {
		log.Warnf("登录被限流拦截 reason=%s ip=%s account=%q retry_after=%s", reason, ip, uLogindata.Username, retryAfter.Round(time.Second))
		writeAuthAudit(pnctx, uLogindata.Username, "login", "管理员登录[限流锁定]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "登录失败次数过多，请稍后再试")
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	// 2. 查账号：已删除用户(deleted_at不为空)不允许登录；严格排除空串 phone/email 匹配，并 LIMIT 2 拒绝多账号共享同一手机号/邮箱产生的身份歧义
	var users []SysAdmin
	err := db.SelectContext(ctx, &users, `
		SELECT user_id, username, password, password2, avatar, roles, status
		FROM db_sys_admin
		WHERE deleted_at IS NULL
		  AND (
		    user_id = $1
		    OR username = $1
		    OR (phone <> '' AND phone = $1)
		    OR (email <> '' AND email = $1)
		  )
		LIMIT 2`, uLogindata.Username)
	if err != nil {
		log.Errorln("登录查询管理员失败:", err)
		return err
	}
	if len(users) != 1 {
		// 统一耗时与提示，防止攻击者枚举账号是否存在或存在重复手机号/邮箱
		utils.VerifyDummyPassword(uLogindata.Password)
		defaultLoginGuard.RecordFailure(ip, uLogindata.Username)
		if len(users) > 1 {
			log.Warnf("登录标识命中多个管理员账号，已拒绝 account=%q ip=%s", uLogindata.Username, ip)
			writeAuthAudit(pnctx, uLogindata.Username, "login", "管理员登录[账号标识歧义]", ip)
		} else {
			writeAuthAudit(pnctx, uLogindata.Username, "login", "管理员登录[账号或密码错误]", ip)
		}
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "账号或密码错误")
	}
	user := users[0]
	// 按规范 user.UserId 再次检查 (IP, 账号) 锁定态，防止攻击者轮换 username/phone/email 别名绕过 5 次失败限制
	if locked, retryAfter, reason := defaultLoginGuard.Check(ip, user.UserId); locked {
		log.Warnf("登录被限流拦截（别名归并） reason=%s ip=%s user_id=%s retry_after=%s", reason, ip, user.UserId, retryAfter.Round(time.Second))
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[限流锁定]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "登录失败次数过多，请稍后再试")
	}

	// 3. 先校验口令（支持 bcrypt 慢哈希与升级前 32 位 MD5 常量时间比对自动原地升级），密码错统一提示防账号枚举
	pwdOK, needUpgrade := utils.VerifyPassword(user.Password, uLogindata.Password)
	if !pwdOK {
		defaultLoginGuard.RecordFailure(ip, uLogindata.Username, user.UserId)
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[密码错误]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "账号或密码错误")
	}

	// 口令验证通过后再按白名单状态检查（仅 status==1 允许登录），明确提示停用/禁用/冻结原因避免正常用户反复误试触发锁定
	if user.Status != 1 {
		log.Warnf("非启用状态管理员尝试登录 user_id=%s status=%d ip=%s", user.UserId, user.Status, ip)
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[账号状态不可用]", ip)
		switch user.Status {
		case -1:
			return pnctx.RespErr(utils.Resp_code_loginFail10031, utils.RespCodeEnum(utils.Resp_code_loginFail10031).CodeParse())
		case -2:
			return pnctx.RespErr(utils.Resp_code_loginFail10032, utils.RespCodeEnum(utils.Resp_code_loginFail10032).CodeParse())
		default:
			return pnctx.RespErr(utils.Resp_code_loginFail10033, utils.RespCodeEnum(utils.Resp_code_loginFail10033).CodeParse())
		}
	}

	// 升级前的历史 32 位哈希验证通过后，立即原地升级为带随机盐的 bcrypt
	if needUpgrade {
		if upgraded, herr := utils.HashPassword(uLogindata.Password); herr == nil {
			if _, uerr := db.ExecContext(ctx, "UPDATE db_sys_admin SET password=$1 WHERE user_id=$2", upgraded, user.UserId); uerr != nil {
				log.Warnf("原地升级管理员登录密码为 bcrypt 失败 user_id=%s: %v", user.UserId, uerr)
			} else {
				user.Password = upgraded
			}
		}
	}

	// 4. 二次密码:带了就必须对,对了这次登录才可以把别处的登录踢掉(排在登录密码之后:密码不对的人探不出别的)
	// 没有单独设置过(空串)的账号,二次密码就是登录密码
	takeover := uLogindata.Password2 != ""
	if takeover {
		stored2 := user.Password2
		separatePwd2 := stored2 != ""
		if !separatePwd2 {
			stored2 = user.Password
		}
		ok2, needUpgrade2 := utils.VerifyPassword(stored2, uLogindata.Password2)
		if !ok2 {
			defaultLoginGuard.RecordFailure(ip, uLogindata.Username, user.UserId)
			writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[二次密码错误]", ip)
			return pnctx.RespErr(utils.Resp_code_loginFail10035, utils.RespCodeEnum(utils.Resp_code_loginFail10035).CodeParse())
		}
		if needUpgrade2 && separatePwd2 {
			if upgraded2, herr := utils.HashPassword(uLogindata.Password2); herr == nil {
				if _, uerr := db.ExecContext(ctx, "UPDATE db_sys_admin SET password2=$1 WHERE user_id=$2", upgraded2, user.UserId); uerr != nil {
					log.Warnf("原地升级管理员二次密码为 bcrypt 失败 user_id=%s: %v", user.UserId, uerr)
				}
			}
		}
	}

	// 5. 读取菜单与权限:角色编码只作为参数传给数据库,不拼进SQL(编码里带引号也只是查不到这个角色)
	// 没有角色的用户不能登录(回"角色不存在");停用的角色(status不是1)不给权限
	if len(user.Roles) == 0 {
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[无有效角色]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10005, utils.RespCodeEnum(utils.Resp_code_loginFail10005).CodeParse())
	}
	var roleMenuSets []pg.StringArray
	// 停用的角色(status不是1)不给权限
	err = db.SelectContext(ctx, &roleMenuSets, "select menuset from db_sys_role where code = any($1) and status = 1 order by id", user.Roles)
	if err != nil {
		log.Errorln("登录查询角色权限失败:", err)
		return pnctx.RespErr(utils.Resp_code_loginFail10005, utils.RespCodeEnum(utils.Resp_code_loginFail10005).CodeParse())
	}
	if len(roleMenuSets) == 0 {
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[角色均已停用或不存在]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10005, utils.RespCodeEnum(utils.Resp_code_loginFail10005).CodeParse())
	}

	// 合并菜单
	sMenuSets := []string{}
	for _, menuSet := range roleMenuSets {
		sMenuSets = c.setMerge2(sMenuSets, menuSet)
	}

	// 6. 创建 JWT
	tokenid, token, err := middleware.GenerateJWT(user.UserId, user.Roles, pnctx.Context().RemoteAddr().String())
	if err != nil {
		return pnctx.RespErr(utils.Resp_code_loginFail10004, utils.RespCodeEnum(utils.Resp_code_loginFail10004).CodeParse())
	}

	// 顺手清掉已经过期的令牌行:令牌只管TokenLife这么久,登录超过这个时间的行已经没有用了;清不掉只记日志,不耽误登录
	// 要排在登记新令牌之前:过期的行不算"已经登录着"
	if _, err := db.ExecContext(ctx, "delete from db_sys_tokenlist where created_at < $1", time.Now().Add(-middleware.TokenLife)); err != nil {
		log.Println(err)
	}

	// 7. 写入令牌表（单点登录由唯一约束 user_type+user_id 原子保证）
	tokenParams := make(map[string]interface{})
	tokenParams["token_id"] = tokenid
	tokenParams["user_type"] = 1 // 1=管理员,2=用户;这里登录的都是管理员表里的人,操作日志的user_type取的就是它
	tokenParams["user_id"] = user.UserId
	tokenParams["roles"] = user.Roles
	tokenParams["menuset"] = sMenuSets
	tokenParams["ip"] = ip
	tokenParams["created_at"] = time.Now()

	retTokenid, err := c.SVC.InsertTokenList(pnctx, tokenParams, takeover)
	if err != nil {
		return pnctx.RespErr(utils.Resp_code_loginFail10004, utils.RespCodeEnum(utils.Resp_code_loginFail10004).CodeParse())
	}
	if retTokenid == 0 {
		// 一个账号只能有一处登录:这个账号已经在别处登录着,没有登记新令牌。前端据此要二次密码,带上它再登录一次
		return pnctx.RespErr(utils.Resp_code_loginFail10034, utils.RespCodeEnum(utils.Resp_code_loginFail10034).CodeParse())
	}

	// 顶号成功后同步断开原 WebSocket 会话，确保旧会话立即下线
	if takeover {
		utils.NotifyKickUsers([]string{user.UserId})
	}
	defaultLoginGuard.ResetAccount(ip, uLogindata.Username, user.UserId)

	// 8. 更新登录:令牌这时已经登记好了(别处的登录也可能已经被换掉),这一步只是给页面看的,出错只记日志,不让这次登录失败。
	// 不然会出现"原来的人被踢了、新的人也没登上",或者留下一行谁都没拿到的令牌、下次登录平白要二次密码
	strSQL := "update db_sys_admin set last_login_ip=$1,last_login_at=$2 where user_id=$3"
	if _, err = db.ExecContext(ctx, strSQL, ip, time.Now(), user.UserId); err != nil {
		log.Println(err)
	}

	if takeover {
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[顶号成功]", ip)
	} else {
		writeAuthAudit(pnctx, user.UserId, "login", "管理员登录[成功]", ip)
	}

	rolesPlus := []string{"admin", "r_Admin"}
	roles := c.setMerge2(user.Roles, rolesPlus)
	return pnctx.RespOK(fiber.Map{
		"avatar":       user.Avatar,   // 头像
		"userid":       user.UserId,   // 用户id
		"username":     user.Username, // 用户名
		"nickname":     user.Username, // 昵称
		"roles":        roles,
		"permissions":  []string{"*:*:*"},
		"accessToken":  token,
		"refreshToken": token,
		"expires":      time.Now().Add(middleware.TokenLife).Format("2006-01-02 15:04:05"), // 和令牌本身的有效期是同一个值
		"tokenid":      retTokenid,
		"MenuSets":     sMenuSets,
	}, "登录成功")
}

func (c *UserAuthCont) Page_Logout(pnctx *pncontext.PnContext) error {
	// 删除 db_sys_tokenlist 在线记录使令牌立即失效，并断开该账号的 WebSocket 会话
	// 取令牌、验签和IsAuthenticated中间件用的是同一套(middleware.TokenFromRequest、ParseJWT);
	// 签名必须有效;已过期的令牌也能完成清理;解析失败不影响登出
	if payload, err := middleware.ParseJWT(middleware.TokenFromRequest(pnctx.Ctx), true); err == nil && payload.ID != "" && pnctx.DB != nil {
		ctx, cancel := pnctx.DBContext()
		defer cancel()
		if _, err := pnctx.DB.ExecContext(ctx, "delete from db_sys_tokenlist where token_id=$1", payload.ID); err != nil {
			log.Println(err)
		}
		if payload.UserId != "" {
			utils.NotifyKickUsers([]string{payload.UserId})
			writeAuthAudit(pnctx, payload.UserId, "logout", "管理员退出登录[成功]", strings.Clone(pnctx.IP()))
		}
	}

	pnctx.ClearCookie()
	return pnctx.RespOK(nil, "退出成功")
}

func init() {
	pagePath := "/sysauth/auth"
	LController := &UserAuthCont{}
	// 登录、退出不用登录就能调：注册成不用登录的页面
	routers.RegisterPublicController(core.GConfig, "web", pagePath, LController)
}
