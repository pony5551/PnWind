package sysauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/session"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
)

// OidcLoginPath OIDC 回调跳回管理前端登录页的路径前缀，默认 "/mgr/#/login"（管理前端部署在 public/mgr/）；
// 如部署在其他路径下，上层应用可在启动装配（main.go）中按需覆盖。
var OidcLoginPath = "/mgr/#/login"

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

// insertAuthAudit 认证安全审计日志落库函数，默认同步写库保证关键审计不丢失（单测可临时替换计数）。
var insertAuthAudit = logutils.DbInsertLogOpt

// writeAuthAudit 写入认证安全审计日志（登录成功/失败/锁定/顶号/退出），绝不记录任何明文或哈希口令。
func writeAuthAudit(pnctx *pncontext.PnContext, userType int16, userID, event, details, ip string) {
	if pnctx == nil || pnctx.DB == nil {
		return
	}
	item := logutils.SysOptLogItem{
		UserType:  userType,
		UserId:    truncateRunes(userID, 50),
		Type:      "认证安全",
		Events:    event,
		Details:   details,
		PagePath:  "/web/sysauth/auth",
		PageQuery: logutils.Query(string(pnctx.Request().URI().QueryString())),
		PageForm:  "",
		Ip:        ip,
	}
	_ = insertAuthAudit(pnctx.DB, &item)
}

// Page_Config 登录页据此显示哪些登录入口及口令传输协商协议
func (c *UserAuthCont) Page_Config(pnctx *pncontext.PnContext) error {
	return pnctx.RespOK(fiber.Map{
		"ldap":           authservice.LdapConf.Enabled,
		"oidc":           authservice.OidcConf.Enabled,
		"oidcPrimary":    authservice.OidcConf.Enabled && authservice.OidcConf.Primary,
		"pwdProtocol":    utils.PwdModePlain,
		"allowLegacyMD5": utils.IsLegacyMD5Allowed(),
	}, "")
}

func (c *UserAuthCont) Page_Login(pnctx *pncontext.PnContext) error {
	db := pnctx.DB
	if pnctx.DB == nil {
		return pnctx.RespErr(utils.Resp_code_loginFail10006, utils.RespCodeEnum(utils.Resp_code_loginFail10006).CodeParse())
	}

	type UserLogindata struct {
		Username  string `json:"username"  xml:"username"  form:"username"  validate:"required,min=1,max=100" label:"用户名" trim:"true"`
		Password  string `json:"password"  xml:"password"  form:"password"  validate:"required,min=1,max=255" label:"密码"` // plain 模式为明文，兼容模式为三重 MD5；auth=ldap 时为明文
		Password2 string `json:"password2" validate:"omitempty,max=255"     label:"二次密码"`                                 // 二次密码：账号已在别处登录时携带，与 password 遵循同一传输协议
		PwdMode   string `json:"pwd_mode"  validate:"omitempty,oneof=plain md5x3" label:"口令协议"`
		Code      string `json:"code"      xml:"code"      form:"code"      validate:"omitempty,max=32"`
		Auth      string `json:"auth"      validate:"omitempty,oneof=ldap"  label:"登录方式"` // 登录方式：空串本地，ldap
		Totp      string `json:"totp"      validate:"omitempty,max=16"`                   // 两步验证码：开了两步验证的本地账号才要带
		Remember  bool   `json:"remember"`                                                // 两步验证码对了时，信任这个浏览器 30 天
	}

	uLogindata := new(UserLogindata)
	if err := pnctx.Bind(uLogindata); err != nil {
		return err
	}

	ip := strings.Clone(pnctx.IP()) // 只记地址，不带端口；和鉴权中间件、created_ip 同源
	pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, uLogindata.PwdMode)
	authSource := "local"
	if uLogindata.Auth == "ldap" {
		authSource = "ldap"
	}
	if err := hooks.Default.EmitBeforeAdminLogin(pnctx.Ctx.Context(), hooks.AuthEvent{
		UserType: sysmodels.UserTypeAdmin,
		UserID:   uLogindata.Username,
		IP:       ip,
		Source:   authSource,
	}); err != nil {
		return err
	}

	// 1. 防爆破限流与并发额度原子预占（按 IP + 账号双维度，本地与 LDAP 共用，消除并发 TOCTOU 穿透）：
	// 限流拦截仅在锁定周期首次触发时落库 1 条审计记录，并对文本日志做窗口限频，防止攻击者持续发包写爆 db_sys_logopt。
	ticket := authservice.DefaultAdminLoginGuard.TryAcquire(ip, uLogindata.Username)
	defer ticket.Release()
	if ticket.Locked {
		if ticket.ShouldLog {
			log.Warnf("登录被限流拦截 reason=%s ip=%s account=%q retry_after=%s", ticket.Reason, ip, uLogindata.Username, ticket.RetryAfter.Round(time.Second))
		}
		if ticket.ShouldAudit {
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, uLogindata.Username, "login", "管理员登录[限流锁定]", ip)
		}
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "登录失败次数过多，请稍后再试")
	}

	// LDAP 登录:口令拿去 LDAP 验,不比本地口令,不走两步验证
	if uLogindata.Auth == "ldap" {
		return c.ldapLogin(pnctx, ip, uLogindata.Username, uLogindata.Password, ticket)
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	// 2. 查本地账号：已删除用户(deleted_at不为空)与外部账号(auth_src<>'')不允许本地口令登录；
	// 严格排除空串 phone/email 匹配，并 LIMIT 2 拒绝多本地账号共享同一手机号/邮箱产生的身份歧义；
	// 过滤 auth_src = '' 同时避免外部账号同名/同邮箱挤占本地账号登录，也不暴露该标识是否为外部账号。
	users, err := database.Select[SysAdmin](ctx, db, "select "+adminCols+` from db_sys_admin
		where deleted_at is null
		  and auth_src = ''
		  and (
		    user_id = $1
		    or username = $1
		    or (phone <> '' and phone = $1)
		    or (email <> '' and email = $1)
		  )
		limit 2`, uLogindata.Username)
	if err != nil {
		log.Errorln("登录查询管理员失败:", err)
		return err
	}
	if len(users) != 1 {
		// 统一耗时与提示，防止攻击者枚举账号是否存在、是否为外部账号或存在重复手机号/邮箱
		utils.VerifyDummyPassword(uLogindata.Password)
		ticket.ConfirmFailure()
		if len(users) > 1 {
			log.Warnf("登录标识命中多个管理员账号，已拒绝 account=%q ip=%s", uLogindata.Username, ip)
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, uLogindata.Username, "login", "管理员登录[账号标识歧义]", ip)
		} else {
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, uLogindata.Username, "login", "管理员登录[账号或密码错误]", ip)
		}
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "账号或密码错误")
	}
	user := users[0]

	// 按规范 user.UserId 原子追加预占 (IP, 账号) 额度，防止并发轮换 username/phone/email 别名绕过 5 次失败限制
	if aliasLock := ticket.AcquireAlias(user.UserId); aliasLock.Locked {
		if aliasLock.ShouldLog {
			log.Warnf("登录被限流拦截（别名归并） reason=%s ip=%s user_id=%s retry_after=%s", aliasLock.Reason, ip, user.UserId, aliasLock.RetryAfter.Round(time.Second))
		}
		if aliasLock.ShouldAudit {
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[限流锁定]", ip)
		}
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "登录失败次数过多，请稍后再试")
	}

	// 3. 先校验口令（支持 Argon2id、bcrypt 与升级前 32 位 MD5 双轨核对与无感升级），密码错统一提示防账号枚举
	pwdOK, needUpgrade, downgradeRejected := utils.VerifyPasswordForMode(user.Password, uLogindata.Password, pwdMode)
	if downgradeRejected {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[拒绝降级协议]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "当前客户端协议过旧，请刷新页面后重试")
	}
	if !pwdOK {
		ticket.ConfirmFailure()
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[密码错误]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10030, "账号或密码错误")
	}

	// 口令验证通过后再按白名单状态检查（仅 status==1 允许登录），明确提示停用/禁用/冻结原因避免正常用户反复误试触发锁定
	if code := statusCode(user.Status); code != 0 {
		log.Warnf("非启用状态管理员尝试登录 user_id=%s status=%d ip=%s", user.UserId, user.Status, ip)
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[账号状态不可用]", ip)
		return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
	}

	// 存量摘要在登录核对通过后立即原地升级（plain 模式升级为 Argon2id，兼容模式升级为 bcrypt）
	if needUpgrade {
		if upgraded, herr := utils.HashPasswordForMode(uLogindata.Password, pwdMode); herr == nil {
			if _, uerr := db.Exec(ctx, "UPDATE db_sys_admin SET password=$1 WHERE user_id=$2", upgraded, user.UserId); uerr != nil {
				log.Warnf("原地升级管理员登录密码摘要失败 user_id=%s: %v", user.UserId, uerr)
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
		ok2, needUpgrade2, downgradeRejected2 := utils.VerifyPasswordForMode(stored2, uLogindata.Password2, pwdMode)
		if downgradeRejected2 {
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[二次密码拒绝降级协议]", ip)
			return pnctx.RespErr(utils.Resp_code_loginFail10035, "当前客户端协议过旧，请刷新页面后重试")
		}
		if !ok2 {
			ticket.ConfirmFailure()
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[二次密码错误]", ip)
			return pnctx.RespErr(utils.Resp_code_loginFail10035, utils.RespCodeEnum(utils.Resp_code_loginFail10035).CodeParse())
		}
		if needUpgrade2 && separatePwd2 {
			if upgraded2, herr := utils.HashPasswordForMode(uLogindata.Password2, pwdMode); herr == nil {
				if _, uerr := db.Exec(ctx, "UPDATE db_sys_admin SET password2=$1 WHERE user_id=$2", upgraded2, user.UserId); uerr != nil {
					log.Warnf("原地升级管理员二次密码摘要失败 user_id=%s: %v", user.UserId, uerr)
				}
			}
		}
	}

	// 5. 两步验证(排在口令之后:口令不对的人探不出这个账号开没开):带着这个账号的受信浏览器cookie就不用验证码;
	// 没带验证码回-10036,前端据此显示验证码输入框、再提交一次;验证码不对回-10037,同一个账号错得太多回-10039(见authservice.TotpCheck)
	trusting := false // 这次验了验证码、而且勾了"信任这个浏览器":登录成了才登记
	if user.TotpSecret != "" && !trustedValid(pnctx, user.UserId) {
		// 这个账号已经在别处登录着、这次又没带二次密码:先回-10034去要二次密码,不往下验验证码。
		// 验证码对上了当场就记成用掉(见TotpCheck),所以要让它只出现在最后那一次提交里:
		// 留到signIn里才回-10034的话,带着二次密码重新提交的那一次,同一个验证码已经用过了
		if !takeover && c.SVC.SignedIn(pnctx, user.UserId) {
			return pnctx.RespErr(utils.Resp_code_loginFail10034, utils.RespCodeEnum(utils.Resp_code_loginFail10034).CodeParse())
		}
		if uLogindata.Totp == "" {
			return pnctx.RespErr(utils.Resp_code_loginFail10036, utils.RespCodeEnum(utils.Resp_code_loginFail10036).CodeParse())
		}
		if code := authservice.TotpCheck(user.UserId, user.TotpSecret, uLogindata.Totp); code != 0 {
			writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[两步验证码错误]", ip)
			return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
		}
		trusting = uLogindata.Remember
	}

	// 6. 通过检测，签发令牌并登记会话
	data, code := c.signIn(pnctx, ip, &user, takeover)
	if code != 0 {
		return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
	}
	ticket.ReleaseSuccess()
	if trusting {
		issueTrusted(pnctx, user.UserId)
	}
	return pnctx.RespOK(data, "登录成功")
}

// statusCode 账号状态白名单检查（仅 status == 1 启用允许登录），本地账号、外部账号同一个规则。
func statusCode(status int) int {
	switch status {
	case 1:
		return 0
	case -1:
		return utils.Resp_code_loginFail10031
	case -2:
		return utils.Resp_code_loginFail10032
	default:
		// 停用（0）及其他非启用状态均拒绝登录
		return utils.Resp_code_loginFail10033
	}
}

// signIn 登录的后半段，本地、LDAP、OIDC 三条路共用：账号已经验明之后，
// 取角色 → 合并权限 → 签发令牌 → 登记令牌表 → 顶号踢旧 WS → 更新登录时间 → 写审计日志，返回回给前端的 data。
// 不成功时 data 是 nil、code 是错误码（提示用 CodeParse）。
// takeover 为真时这个账号在别处的登录被顶掉；为假而且已经在别处登录着，回 -10034（要二次密码）
func (c *UserAuthCont) signIn(pnctx *pncontext.PnContext, ip string, user *SysAdmin, takeover bool) (fiber.Map, int) {
	db := pnctx.DB
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	// 读取菜单与权限:角色编码只作为参数传给数据库,不拼进SQL(编码里带引号也只是查不到这个角色)
	// 没有角色的用户不能登录(回"角色不存在");停用的角色(status不是1)不给权限
	if len(user.Roles) == 0 {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[无有效角色]", ip)
		return nil, utils.Resp_code_loginFail10005
	}
	// 停用的角色(status不是1)不给权限
	roleMenuSets, err := database.SelectScalar[database.StringArray](ctx, db, "select menuset from db_sys_role where code = any($1) and status = 1 order by id", user.Roles)
	if err != nil {
		log.Errorln("登录查询角色权限失败:", err)
		return nil, utils.Resp_code_loginFail10005
	}
	if len(roleMenuSets) == 0 {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[角色均已停用或不存在]", ip)
		return nil, utils.Resp_code_loginFail10005
	}

	// 合并菜单
	sMenuSets := []string{}
	for _, menuSet := range roleMenuSets {
		sMenuSets = c.setMerge2(sMenuSets, menuSet)
	}

	// 创建 JWT
	tokenid, token, err := middleware.GenerateJWT(user.UserId, user.Roles, pnctx.Context().RemoteAddr().String())
	if err != nil {
		return nil, utils.Resp_code_loginFail10004
	}

	// 写入令牌表（单点登录与本账号已过期令牌覆盖由唯一约束 user_type+user_id 原子保证；
	// 全表历史过期行交由 authservice 定时任务按 idx_sys_tokenlist_created_at 索引周期清理，避免每次登录触发全表删行锁竞争）
	tokenParams := make(map[string]interface{})
	tokenParams["token_id"] = tokenid
	tokenParams["user_type"] = sysmodels.UserTypeAdmin // 1=管理员,2=用户;这里登录的都是管理员表里的人,操作日志的user_type取的就是它
	tokenParams["user_id"] = user.UserId
	tokenParams["roles"] = user.Roles
	tokenParams["menuset"] = sMenuSets
	tokenParams["ip"] = ip
	tokenParams["created_at"] = time.Now()

	retTokenid, err := c.SVC.InsertTokenList(pnctx, tokenParams, takeover)
	if err != nil {
		return nil, utils.Resp_code_loginFail10004
	}
	if retTokenid == 0 {
		// 一个账号只能有一处登录:这个账号已经在别处登录着,没有登记新令牌。前端据此要二次密码,带上它再登录一次
		return nil, utils.Resp_code_loginFail10034
	}

	// 顶号成功后同步断开原 WebSocket 会话，确保旧会话立即下线
	if takeover {
		utils.NotifyKickUsers([]string{user.UserId})
	}

	// 更新登录:令牌这时已经登记好了(别处的登录也可能已经被换掉),这一步只是给页面看的,出错只记日志,不让这次登录失败。
	// 不然会出现"原来的人被踢了、新的人也没登上",或者留下一行谁都没拿到的令牌、下次登录平白要二次密码
	strSQL := "update db_sys_admin set last_login_ip=$1,last_login_at=$2 where user_id=$3"
	if _, err = db.Exec(ctx, strSQL, ip, time.Now(), user.UserId); err != nil {
		log.Println(err)
	}

	if takeover {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[顶号成功]", ip)
	} else {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "管理员登录[成功]", ip)
	}
	src := user.AuthSrc
	if src == "" {
		src = "local"
	}
	hooks.Default.EmitAfterAdminLogin(pnctx.Ctx.Context(), hooks.AuthEvent{
		UserType: sysmodels.UserTypeAdmin,
		UserID:   user.UserId,
		IP:       ip,
		Source:   src,
	})

	rolesPlus := []string{"admin", "r_Admin"}
	roles := c.setMerge2(user.Roles, rolesPlus)
	return fiber.Map{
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
	}, 0
}

// ldapLogin 登录页选了 LDAP：认证失败、没被允许登录统一回 -10038，具体原因只记日志
func (c *UserAuthCont) ldapLogin(pnctx *pncontext.PnContext, ip, username, password string, ticket *authservice.AdminLoginTicket) error {
	if !authservice.LdapConf.Enabled {
		return pnctx.RespErr(utils.Resp_code_loginFail10038, utils.RespCodeEnum(utils.Resp_code_loginFail10038).CodeParse())
	}
	u, err := authservice.LdapAuth(username, password)
	if err != nil {
		ticket.ConfirmFailure()
		log.Printf("LDAP 登录失败 %q: %v", username, err)
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, username, "login", "LDAP管理员登录[认证失败]", ip)
		return pnctx.RespErr(utils.Resp_code_loginFail10038, utils.RespCodeEnum(utils.Resp_code_loginFail10038).CodeParse())
	}
	roles := authservice.LdapConf.UserRoles
	if u.Admin {
		roles = authservice.LdapConf.AdminRoles
	}
	data, code := c.extSignIn(pnctx, ip, u, roles)
	if code != 0 {
		return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
	}
	ticket.ReleaseSuccess()
	return pnctx.RespOK(data, "登录成功")
}

// extSignIn 外部认证通过之后：找到或建出管理员表里的那一行，查状态，再走 signIn。
// 外部账号已经在别处登录着就直接顶掉：外部认证本身就证明了是本人，等于带了二次密码
func (c *UserAuthCont) extSignIn(pnctx *pncontext.PnContext, ip string, u authservice.ExtUser, roles []string) (fiber.Map, int) {
	user, err := c.SVC.ExtAccount(pnctx, u, roles)
	if errors.Is(err, errExtDeleted) {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, u.Username, "login", "外部管理员登录[账号已删除]", ip)
		return nil, utils.Resp_code_loginFail10002 // 和本地一样:删除了的账号回"用户不存在"
	}
	if err != nil {
		log.Printf("%s 账号 %q 落库失败: %v", u.Src, u.Username, err)
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, u.Username, "login", "外部管理员登录[落库失败]", ip)
		return nil, utils.Resp_code_loginFail10038
	}
	if code := statusCode(user.Status); code != 0 {
		writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, user.UserId, "login", "外部管理员登录[账号状态不可用]", ip)
		return nil, code
	}
	return c.signIn(pnctx, ip, user, true)
}

// Page_OidcLogin 登录页的 OIDC 按钮整页跳到这里（GET），再 302 到身份提供方
func (c *UserAuthCont) Page_OidcLogin(pnctx *pncontext.PnContext) error {
	if !authservice.OidcConf.Enabled {
		return pnctx.SendStatus(fiber.StatusNotFound)
	}
	to, state := authservice.OidcStart()
	oidcCookie(pnctx, oidcStateCookie, state, authservice.OidcStateLife)
	return pnctx.Redirect().Status(fiber.StatusFound).To(to)
}

// Page_OidcCallback 身份提供方登录完 302 回到这里（GET）。成功：登记好令牌，把登录结果记在一张 60 秒的一次性票上，
// 带着票回登录页，前端拿票调 oidcticket 换登录结果；令牌本身不放进地址（地址会留在浏览器历史、各处的日志里）。
// 票同时绑在这个浏览器上（cookie oidc_ticket 存票的 sha256）：别人把他自己走完 OIDC 拿到的带票地址发给你，
// 你的浏览器里没有这个 cookie，换不出他的登录，不会被登进别人的账号（登录 CSRF）。
// 失败：带着简短的原因回登录页
func (c *UserAuthCont) Page_OidcCallback(pnctx *pncontext.PnContext) error {
	if !authservice.OidcConf.Enabled {
		return pnctx.SendStatus(fiber.StatusNotFound)
	}
	state := pnctx.Cookies(oidcStateCookie)
	oidcCookieClear(pnctx, oidcStateCookie) // 不管后面成不成，这个 state 都作废
	u, fail := authservice.OidcFinish(state, pnctx.Query("state"), pnctx.Query("code"), pnctx.Query("error"), pnctx.Query("error_description"))
	if fail != "" {
		return oidcBack(pnctx, "oidc_error", fail)
	}
	if pnctx.DB == nil {
		return oidcBack(pnctx, "oidc_error", "login_failed")
	}
	roles := authservice.OidcConf.UserRoles
	if u.Admin {
		roles = authservice.OidcConf.AdminRoles
	}
	ip := strings.Clone(pnctx.IP())
	data, code := c.extSignIn(pnctx, ip, u, roles)
	switch code {
	case 0:
	case utils.Resp_code_loginFail10002, utils.Resp_code_loginFail10031, utils.Resp_code_loginFail10032, utils.Resp_code_loginFail10033:
		return oidcBack(pnctx, "oidc_error", "account_disabled")
	default:
		return oidcBack(pnctx, "oidc_error", "login_failed")
	}
	ticket := authservice.RandToken(32)
	if !putOidcTicket(pnctx.Ctx.Context(), ticket, data, oidcTicketLife) {
		return oidcBack(pnctx, "oidc_error", "busy")
	}
	oidcCookie(pnctx, oidcTicketCookie, authservice.TrustedHash(ticket), oidcTicketLife)
	return oidcBack(pnctx, "ticket", ticket)
}

// Page_OidcTicket 拿票换登录结果（和 login 回的 data 一样）。票只能用一次，
// 而且要这个浏览器带着回调时种下的 cookie oidc_ticket、和票对得上（见 Page_OidcCallback）；cookie 比完不管成不成都删掉
func (c *UserAuthCont) Page_OidcTicket(pnctx *pncontext.PnContext) error {
	boundHash := pnctx.Cookies(oidcTicketCookie)
	oidcCookieClear(pnctx, oidcTicketCookie)
	var form struct {
		Ticket string `json:"ticket"`
	}
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	data, ok := takeOidcTicket(pnctx.Ctx.Context(), form.Ticket) // 对不上 cookie 的票也取走作废：带票的地址落到别的浏览器里，这张票就不能再用
	bound := boundHash != "" && subtle.ConstantTimeCompare([]byte(boundHash), []byte(authservice.TrustedHash(form.Ticket))) == 1
	if !authservice.OidcConf.Enabled || form.Ticket == "" || !ok || !bound {
		return pnctx.RespErr(utils.Resp_code_loginFail10038, utils.RespCodeEnum(utils.Resp_code_loginFail10038).CodeParse())
	}
	return pnctx.RespOK(data, "登录成功")
}

// oidcBack 302 回管理前端的登录页：<OidcLoginPath>?<key>=<value>。value 只会是 randToken 或者小写字母和下划线，不用转义
func oidcBack(pnctx *pncontext.PnContext, key, value string) error {
	return pnctx.Redirect().Status(fiber.StatusFound).To(OidcLoginPath + "?" + key + "=" + value)
}

func (c *UserAuthCont) Page_Logout(pnctx *pncontext.PnContext) error {
	// 删除 db_sys_tokenlist 在线记录使令牌立即失效；管理员退出时同步断开其 WebSocket 会话
	// 取令牌、验签和IsAuthenticated中间件用的是同一套(middleware.TokenFromRequest、ParseJWT);
	// 签名必须有效;已过期的令牌也能完成清理;解析失败不影响登出
	if payload, err := middleware.ParseJWT(middleware.TokenFromRequest(pnctx.Ctx), true); err == nil && payload.ID != "" && pnctx.DB != nil {
		ctx, cancel := pnctx.DBContext()
		defer cancel()
		userType, delErr := database.GetScalar[int16](ctx, pnctx.DB, "delete from db_sys_tokenlist where token_id=$1 returning user_type", payload.ID)
		if delErr != nil && !database.IsNoRows(delErr) {
			log.Println(delErr)
		}
		// 无论库中行是否已被删，立即从 L1/L2 与集群缓存摘除该 token_id，杜绝退出后窗口期残留放行
		session.Default().InvalidateTokens(ctx, payload.ID)
		if payload.UserId != "" {
			if delErr == nil && userType == sysmodels.UserTypeAdmin {
				utils.NotifyKickUsers([]string{payload.UserId})
				writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, payload.UserId, "logout", "管理员退出登录[成功]", strings.Clone(pnctx.IP()))
			} else if delErr == nil && userType == sysmodels.UserTypeUser {
				hooks.Default.EmitSessionRevoked(hooks.SessionRevokedEvent{UserIDs: []string{payload.UserId}, Reason: "user_logout"})
				writeAuthAudit(pnctx, sysmodels.UserTypeUser, payload.UserId, "logout", "用户退出登录[成功]", strings.Clone(pnctx.IP()))
			} else if database.IsNoRows(delErr) {
				// 令牌行已过期或已删，仅记录退出审计日志
				writeAuthAudit(pnctx, sysmodels.UserTypeAdmin, payload.UserId, "logout", "退出登录[令牌已失效]", strings.Clone(pnctx.IP()))
			}
		}
	}

	pnctx.ClearCookie()
	return pnctx.RespOK(nil, "退出成功")
}

// -------------------------------------------------------------------------
// OIDC 登录在登录页这一头的东西：两个 cookie、回调之后交给前端的一次性票。和身份提供方打交道的在 syscore/service/authservice
// -------------------------------------------------------------------------

const (
	oidcTicketLife        = 60 * time.Second      // 回到登录页、前端拿票换登录结果，最多这么久
	oidcStateCookie       = "oidc_state"          // 签过名的 state、nonce、过期时刻（authservice.OidcStart 给的），服务端不存
	oidcTicketCookie      = "oidc_ticket"         // 票的 sha256：把票绑在走完这次登录的浏览器上
	oidcTicketCachePrefix = "pnwind:oidc:ticket:" // 统一落入 core/cache，外接 Redis 后天然支持多节点无粘性 OIDC 登录
)

// putOidcTicket 将 OIDC 一次性换取票据写入平台缓存（单机为有界分片 MemoryStore，多活为 Redis Store）。
func putOidcTicket(ctx context.Context, ticket string, data fiber.Map, ttl time.Duration) bool {
	if ticket == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return cache.SetJSON(ctx, cache.Default(), oidcTicketCachePrefix+ticket, data, ttl) == nil
}

// takeOidcTicket 原子消费 OIDC 一次性票据：优先调用 cache.AtomicPopStore.GetAndDelete 杜绝并发重放，
// 非原子存储回退为 Get + Delete；票据不存在、已过期或解码失败均返回 false。
func takeOidcTicket(ctx context.Context, ticket string) (fiber.Map, bool) {
	if ticket == "" {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := oidcTicketCachePrefix + ticket
	store := cache.Default()
	var (
		raw []byte
		ok  bool
	)
	if pop, supportsPop := store.(cache.AtomicPopStore); supportsPop {
		raw, ok = pop.GetAndDelete(ctx, key)
	} else {
		raw, ok = store.Get(ctx, key)
		if ok {
			store.Delete(ctx, key)
		}
	}
	if !ok || len(raw) == 0 {
		return nil, false
	}
	var out fiber.Map
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	return out, true
}

// oidcCookie 种 OIDC 登录用的 cookie（oidc_state、oidc_ticket），life 之后过期。
// 只在登录页的路径下带、页面的脚本读不到、走 HTTPS 时只在 HTTPS 上传；
// Lax：身份提供方 302 回来是顶层的 GET，会带上，别的网站里发起的请求不带
func oidcCookie(pnctx *pncontext.PnContext, name, value string, life time.Duration) {
	pnctx.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    value,
		Path:     authCookiePath,
		MaxAge:   int(life / time.Second),
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
		Secure:   secureCookie(pnctx),
	})
}

// oidcCookieClear 删掉 oidcCookie 种的 cookie
func oidcCookieClear(pnctx *pncontext.PnContext, name string) {
	pnctx.Cookie(&fiber.Cookie{Name: name, Path: authCookiePath, Expires: time.Unix(0, 0), HTTPOnly: true, Secure: secureCookie(pnctx)})
}

// -------------------------------------------------------------------------
// 登录页种的 cookie：受信浏览器的 td（库里的登记在 syscore/service/authservice 的 trusted.go），OIDC 的两个见上面
// -------------------------------------------------------------------------

const (
	trustedCookie = "td"

	// authCookiePath 登录页种的 cookie（受信浏览器的 td、OIDC 的 oidc_state、oidc_ticket）的 Path：只有登录页（/web/sysauth/auth）用得到，别的请求不带
	authCookiePath = "/web/sysauth"
)

// secureCookie 这次请求是不是经 HTTPS 来的：是就给登录页种的 cookie 加 Secure（只在 HTTPS 上传）。
// 服务自己只说 HTTP，HTTPS 一般由前面的反向代理做，所以除了连接本身，也认它转来的 X-Forwarded-Proto。
// 这个头不必来自可信的代理：伪造它，只会让伪造的人自己的 cookie 带上 Secure。
func secureCookie(pnctx *pncontext.PnContext) bool {
	proto, _, _ := strings.Cut(pnctx.Get(fiber.HeaderXForwardedProto), ",")
	return pnctx.Secure() || strings.EqualFold(strings.TrimSpace(proto), "https")
}

// trustedValid 这次请求带的受信浏览器 cookie 是不是这个账号的、没过期的（见 authservice.TrustedValid）
func trustedValid(pnctx *pncontext.PnContext, userId string) bool {
	return authservice.TrustedValid(pnctx.DB, userId, pnctx.Cookies(trustedCookie))
}

// issueTrusted 登记这个浏览器（authservice.IssueTrusted），种 cookie。登记失败不种（原因记进日志了）：这次登录照常，只是下次还要输验证码
func issueTrusted(pnctx *pncontext.PnContext, userId string) {
	token := authservice.IssueTrusted(pnctx.DB, userId, pnctx.Get(fiber.HeaderUserAgent), pnctx.IP())
	if token == "" {
		return
	}
	pnctx.Cookie(&fiber.Cookie{
		Name:     trustedCookie,
		Value:    token,
		Path:     authCookiePath,
		MaxAge:   int(authservice.TrustedLife / time.Second),
		HTTPOnly: true,                        // 页面的脚本读不到
		SameSite: fiber.CookieSameSiteLaxMode, // 别的网站发起的请求不带它
		Secure:   secureCookie(pnctx),         // 走 HTTPS 时只在 HTTPS 上传
	})
}
