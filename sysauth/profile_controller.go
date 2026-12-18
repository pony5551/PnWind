// 文件职责：管理员个人中心控制器（路由 /sysauth/profile/<act>，权限键 m_profile:<act>）。
// 负责当前登录管理员（db_sys_admin）的资料查询、自助修改密码、TOTP 两步验证启停及受信浏览器管理；
// 外部身份源（LDAP/OIDC）账号禁止在此修改密码或两步验证，所有读写严格限定在当前登录管理员本人范围内。
// 线程模型：Fiber 并发请求处理；控制器无可变共享状态，并发改密与启停 TOTP 由数据库条件更新（CAS）兜底。
package sysauth

import (
	"database/sql"
	"errors"

	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
)

// ProfileCont 个人中心：自己的资料、修改密码、两步验证、受信浏览器。要登录，只操作当前登录的人自己的数据
type ProfileCont struct {
	controller.ControllerBase
	SVC ProfileService
}

// extTotpMsg 外部账号改两步验证时的提示
const extTotpMsg = "外部账号的两步验证由身份提供方管理"

// extPwdMsg 外部身份源（LDAP/OIDC）账号尝试在本地修改密码时的提示
const extPwdMsg = "外部账号的密码由身份提供方管理"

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

// Page_edit 修改当前登录管理员本人的昵称（real_name）与简介（remark），路由 /sysauth/profile/edit，权限键 m_profile:edit。
func (c *ProfileCont) Page_edit(pnctx *pncontext.PnContext) error {
	userId := pnctx.UserId()
	if pnctx.TokenList == nil || pnctx.TokenList.GetUserType() != sysmodels.UserTypeAdmin || userId == "" {
		return pnctx.RespErr(utils.Resp_code_authFail30002, utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse())
	}
	var form models.ProfileEditForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	ok, err := c.SVC.Edit(pnctx, form.RealName, form.Remark)
	if err != nil {
		return err
	}
	if !ok {
		return pnctx.RespErr(utils.Resp_code_loginFail10002, utils.RespCodeEnum(utils.Resp_code_loginFail10002).CodeParse())
	}
	return pnctx.RespOK(nil, "个人资料已更新")
}

// Page_setavatar 更新当前登录管理员本人的头像，路由 /sysauth/profile/setavatar，权限键 m_profile:setavatar。
func (c *ProfileCont) Page_setavatar(pnctx *pncontext.PnContext) error {
	userId := pnctx.UserId()
	if pnctx.TokenList == nil || pnctx.TokenList.GetUserType() != sysmodels.UserTypeAdmin || userId == "" {
		return pnctx.RespErr(utils.Resp_code_authFail30002, utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse())
	}
	var form models.ProfileAvatarForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := utils.ValidateAvatar(form.Avatar); err != nil {
		return err
	}
	ok, err := c.SVC.SetAvatar(pnctx, form.Avatar)
	if err != nil {
		return err
	}
	if !ok {
		return pnctx.RespErr(utils.Resp_code_loginFail10002, utils.RespCodeEnum(utils.Resp_code_loginFail10002).CodeParse())
	}
	return pnctx.RespOK(fiber.Map{"avatar": form.Avatar}, "头像已更新")
}

// Page_logs 分页查询当前登录管理员本人的安全与操作日志，路由 /sysauth/profile/logs，权限键 m_profile:logs。
func (c *ProfileCont) Page_logs(pnctx *pncontext.PnContext) error {
	userId := pnctx.UserId()
	if pnctx.TokenList == nil || pnctx.TokenList.GetUserType() != sysmodels.UserTypeAdmin || userId == "" {
		return pnctx.RespErr(utils.Resp_code_authFail30002, utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse())
	}
	params := models.ProfileLogSearchParams{CurrentPage: 1, PageSize: 10}
	if len(pnctx.BodyRaw()) > 0 {
		if err := pnctx.Bind(&params); err != nil {
			return err
		}
	}
	page, err := c.SVC.Logs(pnctx, params)
	if err != nil {
		return err
	}
	return pnctx.RespOK(page, "")
}

// Page_password 管理员自助修改本人登录密码和/或二次密码（路由 /sysauth/profile/password，权限键 m_profile:password）：
//   - 纵深校验当前登录态必须为管理员通道（user_type=1）且 user_id 非空，防止绕过中间件跨通道误操作；
//   - 参数基础校验置于防爆破扣次之前，避免空提交或同密误操作白白消耗原密码试错额度；
//   - 拦截外部身份源（LDAP/OIDC）账号，外部账号不计入本地改密限流表；
//   - 在 bcrypt 慢哈希核验前通过 authservice.AdminPwdTake 预占失败次数，消除并发 TOCTOU 穿透，核验通过后立即清零；
//   - 新密码经服务端 bcrypt 加盐慢哈希入库，事务内按 CAS 条件更新防并发覆写；
//   - 修改登录密码时同步清零 must_change_pwd 并清空本人 db_sys_trusted 受信浏览器；仅改二次密码时保持两者不变；
//   - 保持当前在线会话有效，不吊销本人当前 db_sys_tokenlist 记录。
func (c *ProfileCont) Page_password(pnctx *pncontext.PnContext) error {
	// 1. 管理员通道纵深防御校验（即使不经鉴权中间件直接单测也保证隔离）
	userId := pnctx.UserId()
	if pnctx.TokenList == nil || pnctx.TokenList.GetUserType() != sysmodels.UserTypeAdmin || userId == "" {
		return pnctx.RespErr(utils.Resp_code_authFail30002, utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse())
	}

	// 2. 参数绑定与基础校验（置于防爆破扣次之前，避免前端误操作消耗原密码试错额度）
	var form models.ProfilePasswordForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if form.NewPassword == "" && form.NewPassword2 == "" {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, "新登录密码、新二次密码至少填写一项")
	}
	if form.NewPassword != "" && form.NewPassword == form.OldPassword {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, "新登录密码不能与原登录密码相同")
	}
	pwdMode := utils.PasswordModeFromCtx(pnctx.Ctx, form.PwdMode)
	if form.NewPassword != "" {
		if err := utils.ValidatePasswordInput(form.NewPassword, pwdMode); err != nil {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
		}
	}
	if form.NewPassword2 != "" {
		if err := utils.ValidatePasswordInput(form.NewPassword2, pwdMode); err != nil {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
		}
	}

	// 3. 读取本人账号并拦截外部身份源账号（外部账号直接拒收，不计入本地改密限流表）
	a, err := c.SVC.PasswordAccount(pnctx)
	if errors.Is(err, sql.ErrNoRows) {
		return pnctx.RespErr(utils.Resp_code_loginFail10002, utils.RespCodeEnum(utils.Resp_code_loginFail10002).CodeParse())
	}
	if err != nil {
		return err
	}
	if a.AuthSrc != "" {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, extPwdMsg)
	}

	// 4. 原密码防爆破预占（必须在慢哈希校验之前，消除并发 TOCTOU 穿透）
	if !authservice.AdminPwdTake(userId) {
		return pnctx.RespErr(utils.Resp_code_loginFail10041, utils.RespCodeEnum(utils.Resp_code_loginFail10041).CodeParse())
	}

	// 5. 核对原登录密码（支持 Argon2id / bcrypt / 升级前 32 位 MD5 双轨协议）
	pwdOK, _, downgradeRejected := utils.VerifyPasswordForMode(a.Password, form.OldPassword, pwdMode)
	if downgradeRejected {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "请刷新页面后重新操作")
	}
	if !pwdOK {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "原登录密码不正确")
	}
	authservice.AdminPwdReset(userId)

	// 6. 新密码按协议执行慢哈希（plain 模式采用 Argon2id，兼容模式采用 bcrypt）
	var hashed1, hashed2 string
	if form.NewPassword != "" {
		hashed1, err = utils.HashPasswordForMode(form.NewPassword, pwdMode)
		if err != nil {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
		}
	}
	if form.NewPassword2 != "" {
		hashed2, err = utils.HashPasswordForMode(form.NewPassword2, pwdMode)
		if err != nil {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
		}
	}

	// 7. 事务 CAS 落库与结果返回（保留当前在线登录会话）
	ok, err := c.SVC.SetPassword(pnctx, a.Password, hashed1, hashed2)
	if err != nil {
		return err
	}
	if !ok {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "密码刚刚在别处被修改，请刷新后重试")
	}
	return pnctx.RespOK(nil, "密码已修改")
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
