// 文件职责：普通用户（db_sys_users）网页登录控制器（接口地址 /web/sysuser/auth/login）。
// 管理员登录（auth_controller.go，/web/sysauth/auth）与用户登录分表、分接口隔离；登录后各用各的菜单分组：
// 管理员用管理菜单（db_sys_menus.menu_class 0），用户用用户菜单（menu_class 1），由鉴权中间件隔开。
package sysauth

import (
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
)

// LoginCont 用户登录：「用户管理」里的用户（db_sys_users）的登录入口，接口地址 /web/sysuser/auth/login。
// 和管理员的登录（sysauth 的 UserAuthCont，/web/sysauth/auth）是两个接口、两张表，谁也不去另一张表里找人。
// 登录之后令牌表里记的是 user_type 2：只能用用户菜单（menu_class 1）的接口。
// 退出登录两种人共用 /web/sysauth/auth/logout：它只按令牌的编号删令牌表里的那一行。
type LoginCont struct {
	controller.ControllerBase
	SVC LoginService
}

// userRoleMark 登录结果的 roles 里另加的两个：前端的路由守卫拿菜单的 meta.roles 和它比，用户菜单要的是 r_Users
// （见 sysmgr 的 ReadLevelMenuMemForMain）；管理员登录加的是 admin、r_Admin
var userRoleMark = []string{"user", "r_Users"}

// Page_Login 用手机号、邮箱或用户名称加登录密码登录。账号、密码、状态、权限的核对在 authservice.CheckLogin 里
// （失败次数限制 -10041，账号或密码不对 -10040，待审核 -10042、冻结 -10032、注销 -10043，没有用户菜单的权限 -10044），
// 通过了就签发令牌。
//
// 这个用户已经在别处登录着时不用再输什么，后登录的直接把前一个顶掉（与管理员不同，不要求二次密码）。
func (c *LoginCont) Page_Login(pnctx *pncontext.PnContext) error {
	if pnctx.DB == nil {
		return respCode(pnctx, utils.Resp_code_loginFail10006)
	}
	var form models.LoginForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	user, menuSet, code, err := authservice.CheckLogin(pnctx.DB, form.Account, form.Password, pnctx.IP())
	if err != nil {
		return err
	}
	if code != 0 {
		return respCode(pnctx, code)
	}

	data, code := c.signIn(pnctx, user, menuSet)
	if code != 0 {
		return respCode(pnctx, code)
	}
	return pnctx.RespOK(data, "登录成功")
}

// signIn 账号已经验明之后：签发令牌 → 登记令牌表 → 更新登录时间，返回回给前端的 data（字段和管理员登录的一样，
// 多一个 usertype）。不成功时 data 是 nil、code 是错误码。
func (c *LoginCont) signIn(pnctx *pncontext.PnContext, user *models.SysUser, menuSet []string) (fiber.Map, int) {
	tokenid, token, err := middleware.GenerateJWT(user.UserId, user.Roles, pnctx.Context().RemoteAddr().String())
	if err != nil {
		return nil, utils.Resp_code_loginFail10004
	}

	// 顺手清掉已经过期的令牌行，和管理员登录一样；清不掉只记日志，不耽误登录
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if _, err := pnctx.DB.ExecContext(ctx, "delete from db_sys_tokenlist where created_at < $1", time.Now().Add(-middleware.TokenLife)); err != nil {
		log.Println(err)
	}

	// 登记令牌和管理员登录是同一个做法、同一条语句（sysauth 的 InsertTokenList），只是 user_type 是用户。
	// 一个账号在令牌表里最多一行（唯一约束 user_type + user_id）：这个用户已经有令牌时换成新的，原来的随即失效
	ip := strings.Clone(pnctx.IP()) // 只记地址，不带端口；和鉴权中间件是同一个取法
	retTokenid, err := (&UserAuthService{}).InsertTokenList(pnctx, map[string]interface{}{
		"token_id":   tokenid,
		"user_type":  sysmodels.UserTypeUser,
		"user_id":    user.UserId,
		"roles":      user.Roles,
		"menuset":    menuSet,
		"ip":         ip,
		"created_at": time.Now(),
	}, true)
	if err != nil || retTokenid == 0 {
		return nil, utils.Resp_code_loginFail10004
	}

	// 令牌已经登记好了，这一步只是给页面看的：出错只记日志，不让这次登录失败
	if err = c.SVC.Logined(pnctx, user.UserId, ip); err != nil {
		log.Println(err)
	}
	writeAuthAudit(pnctx, sysmodels.UserTypeUser, user.UserId, "login", "用户登录[成功]", ip)

	return fiber.Map{
		"avatar":       "",
		"userid":       user.UserId,
		"username":     user.Name, // 用户没有登录名：页面右上角显示的是他的名称
		"nickname":     user.Name,
		"roles":        util.RemoveRepeatElement(append([]string(user.Roles), userRoleMark...)),
		"permissions":  []string{"*:*:*"},
		"accessToken":  token,
		"refreshToken": token,
		"expires":      time.Now().Add(middleware.TokenLife).Format("2006-01-02 15:04:05"), // 和令牌本身的有效期是同一个值
		"tokenid":      retTokenid,
		"MenuSets":     menuSet,
		"usertype":     sysmodels.UserTypeUser, // 前端据此知道登录的是用户：管理员登录的结果里没有这一项
	}, 0
}

// respCode 按错误码回它对应的提示
func respCode(pnctx *pncontext.PnContext, code int) error {
	return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
}

func init() {
	// 用户登录：不用登录就能访问。地址为 /sysuser/auth（与管理员登录 /sysauth/auth 分开）。
	pagePath := "/sysuser/auth"
	LController := &LoginCont{}
	LController.CntlrParentName = "用户端"
	LController.CntlrName = "用户登录"
	routers.RegisterPublicController(core.GConfig, "web", pagePath, LController)
}
