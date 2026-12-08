// 文件职责：管理员个人中心控制器（路由 /sysauth/profile/<act>，权限键 m_profile:<act>）。
// 负责当前登录管理员（db_sys_admin）的资料查询、TOTP 两步验证启停及受信浏览器管理；
// 外部身份源（LDAP/OIDC）账号禁止在此修改两步验证，所有读写严格限定在当前登录管理员本人范围内。
// 线程模型：Fiber 并发请求处理；控制器无可变共享状态，并发启停 TOTP 由数据库条件更新（CAS）兜底。
package sysauth

import (
	"database/sql"
	"errors"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
)

// ProfileCont 个人中心：自己的资料、两步验证、受信浏览器。要登录，只操作当前登录的人自己的数据
type ProfileCont struct {
	controller.ControllerBase
	SVC ProfileService
}

// extTotpMsg 外部账号改两步验证时的提示
const extTotpMsg = "外部账号的两步验证由身份提供方管理"

// Page_get 自己的资料
func (c *ProfileCont) Page_get(pnctx *pncontext.PnContext) error {
	p, err := c.SVC.Get(pnctx)
	if errors.Is(err, sql.ErrNoRows) {
		return pnctx.RespErr(utils.Resp_code_loginFail10002, utils.RespCodeEnum(utils.Resp_code_loginFail10002).CodeParse())
	}
	if err != nil {
		return err
	}
	return pnctx.RespOK(p, "")
}

// Page_totpsetup 生成一个新密钥给前端显示成二维码。这时不入库：验证码对上了（totpenable）才存
func (c *ProfileCont) Page_totpsetup(pnctx *pncontext.PnContext) error {
	a, err := c.account(pnctx)
	if err != nil || a == nil {
		return err
	}
	secret := authservice.NewTotpSecret()
	return pnctx.RespOK(fiber.Map{"secret": secret, "url": authservice.TotpURL(a.Username, secret)}, "")
}

// Page_totpenable 用 totpsetup 给的密钥验验证码，对了才存进去
func (c *ProfileCont) Page_totpenable(pnctx *pncontext.PnContext) error {
	var form models.TotpEnableForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	a, err := c.account(pnctx)
	if err != nil || a == nil {
		return err
	}
	if a.TotpSecret != "" {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "两步验证已经开启，要换密钥请先关闭")
	}
	// 和登录算在同一个账号的失败计数、防重放上（见 authservice.TotpCheck）
	if code := authservice.TotpCheck(pnctx.UserId(), form.Secret, form.Code); code != 0 {
		return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
	}
	ok, err := c.SVC.EnableTotp(pnctx, form.Secret)
	if err != nil {
		return err
	}
	// 并发开启场景下由数据库的 totp_secret='' 条件更新（CAS）兜底，未命中说明另一请求已先完成开启
	if !ok {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "两步验证已经开启，要换密钥请先关闭")
	}
	return pnctx.RespOK(nil, "两步验证已开启")
}

// Page_totpdisable 用现在的密钥验验证码，对了才关，并删掉自己全部的受信浏览器
func (c *ProfileCont) Page_totpdisable(pnctx *pncontext.PnContext) error {
	var form models.TotpCodeForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	a, err := c.account(pnctx)
	if err != nil || a == nil {
		return err
	}
	if a.TotpSecret == "" {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "两步验证没有开启")
	}
	if code := authservice.TotpCheck(pnctx.UserId(), a.TotpSecret, form.Code); code != 0 { // 同 totpenable
		return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
	}
	// 传入刚验过的 a.TotpSecret 做条件更新，防止核验与落库期间密钥已被并发替换
	if err = c.SVC.DisableTotp(pnctx, a.TotpSecret); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "两步验证已关闭")
}

// Page_trustedlist 自己没过期的受信浏览器
func (c *ProfileCont) Page_trustedlist(pnctx *pncontext.PnContext) error {
	list, err := c.SVC.TrustedList(pnctx)
	if err != nil {
		return err
	}
	return pnctx.RespOK(list, "")
}

// Page_trusteddel 移除自己的受信浏览器，请求体 {"ids":[1,2]}。
// 这是收回信任（安全上的操作），不是删业务数据，所以不看 OpenDataDelete
func (c *ProfileCont) Page_trusteddel(pnctx *pncontext.PnContext) error {
	var form sysmodels.DataIdsForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.TrustedDel(pnctx, form.Ids); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "已移除")
}

// account 改两步验证的几步共用：取自己的账号，外部账号直接回提示。
// 返回 nil、nil 时响应已经写好了（账号不在了或者是外部账号），调用的地方直接 return
func (c *ProfileCont) account(pnctx *pncontext.PnContext) (*profileAccount, error) {
	a, err := c.SVC.Account(pnctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, pnctx.RespErr(utils.Resp_code_loginFail10002, utils.RespCodeEnum(utils.Resp_code_loginFail10002).CodeParse())
	}
	if err != nil {
		return nil, err
	}
	if a.AuthSrc != "" {
		return nil, pnctx.RespErr(utils.Resp_code_OptFail90002, extTotpMsg)
	}
	return &a, nil
}

// init 注册管理员个人中心控制器到 web 路由池（权限键 m_profile:<act>）。
func init() {
	// 要登录的普通页面：权限键 m_profile:<act>
	routers.RegisterController(core.GConfig, "web", "/sysauth/profile", &ProfileCont{})
}
