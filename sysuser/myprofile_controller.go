// 文件职责：用户端个人中心控制器（路由 /sysuser/myprofile/<act>，权限键 m_myprofile:<act>）。
// 允许当前登录普通用户查询自身资料并修改自身登录密码（原密码兼容 bcrypt 与存量 MD5，新密码统一经 bcrypt 加盐慢哈希入库）。
package sysuser

import (
	"database/sql"
	"errors"

	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	sysmodels "github.com/pony5551/PnWind/sysmgr/models"
	"github.com/pony5551/PnWind/sysuser/models"

	"github.com/gofiber/fiber/v3"
)

// MyProfileCont 用户的个人中心（/sysuser/myprofile，权限键 m_myprofile:<act>）：看自己的资料、改自己的登录密码。
// 用户菜单（menu_class 1）里的页面，只有用户登录了进得来，只碰当前登录的用户自己的那一行。
// 管理员的个人中心是 sysauth 的 ProfileCont（/sysauth/profile，查的是管理员表）
type MyProfileCont struct {
	controller.ControllerBase
	SVC MyProfileService
}

// Page_get 自己的资料
func (c *MyProfileCont) Page_get(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	p, err := c.SVC.Get(pnctx, userId)
	if errors.Is(err, sql.ErrNoRows) {
		return respCode(pnctx, utils.Resp_code_loginFail10002)
	}
	if err != nil {
		return err
	}
	return pnctx.RespOK(p, "")
}

// Page_edit 修改当前登录普通用户本人的名称（name）与简介（remark），路由 /sysuser/myprofile/edit，权限键 m_myprofile:edit。
func (c *MyProfileCont) Page_edit(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	var form models.MyProfileEditForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	ok, err := c.SVC.Edit(pnctx, userId, form.Name, form.Remark)
	if err != nil {
		return err
	}
	if !ok {
		return respCode(pnctx, utils.Resp_code_loginFail10002)
	}
	return pnctx.RespOK(nil, "个人资料已更新")
}

// Page_setavatar 更新当前登录普通用户本人的头像，路由 /sysuser/myprofile/setavatar，权限键 m_myprofile:setavatar。
func (c *MyProfileCont) Page_setavatar(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	var form models.MyProfileAvatarForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := utils.ValidateAvatar(form.Avatar); err != nil {
		return err
	}
	ok, err := c.SVC.SetAvatar(pnctx, userId, form.Avatar)
	if err != nil {
		return err
	}
	if !ok {
		return respCode(pnctx, utils.Resp_code_loginFail10002)
	}
	return pnctx.RespOK(fiber.Map{"avatar": form.Avatar}, "头像已更新")
}

// Page_logs 分页查询当前登录普通用户本人的安全与操作日志，路由 /sysuser/myprofile/logs，权限键 m_myprofile:logs。
func (c *MyProfileCont) Page_logs(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	params := models.MyProfileLogSearchParams{CurrentPage: 1, PageSize: 10}
	if len(pnctx.BodyRaw()) > 0 {
		if err := pnctx.Bind(&params); err != nil {
			return err
		}
	}
	page, err := c.SVC.Logs(pnctx, userId, params)
	if err != nil {
		return err
	}
	return pnctx.RespOK(page, "")
}

// Page_password 改自己的登录密码：原密码对了才换（兼容 bcrypt 与存量 MD5，新密码统一以 bcrypt 慢哈希落库）。
// 原密码错的次数有限制（见 authservice 的 login_guard.go 的 userPwdGuard），
// 错满了回 -10041：拿到一次登录状态的人不能拿这个接口无限次地试原密码。改完这次登录照常有效
func (c *MyProfileCont) Page_password(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	var form models.MyPasswordForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	// 先记成一次失败再往下验，原密码对了清掉（和登录时按账号的做法一样）
	if !authservice.UserPwdTake(userId) {
		return respCode(pnctx, utils.Resp_code_loginFail10041)
	}
	cur, err := c.SVC.Password(pnctx, userId)
	if errors.Is(err, sql.ErrNoRows) {
		return respCode(pnctx, utils.Resp_code_loginFail10002)
	}
	if err != nil {
		return err
	}
	pwdOK, _ := utils.VerifyPassword(cur, form.OldPassword)
	if !pwdOK {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "原密码不正确")
	}
	authservice.UserPwdReset(userId)
	hashedNew, err := utils.HashPassword(form.NewPassword)
	if err != nil {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
	}
	ok, err := c.SVC.SetPassword(pnctx, userId, cur, hashedNew)
	if err != nil {
		return err
	}
	if !ok {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "密码刚刚在别处被改过，请重新登录后再试")
	}
	return pnctx.RespOK(nil, "密码已修改")
}

// Page_paypassword 普通用户首次设置或修改本人支付（资金）密码（路由 /sysuser/myprofile/paypassword，权限键 m_myprofile:paypassword）：
//   - 首次设置（库内 pay_password 为空）必须校验当前登录密码（前端三重 MD5），走 UserPwdTake/UserPwdReset 防爆破；
//   - 已有支付密码时必须校验原支付密码（前端五重 MD5），走 UserPayPwdTake/UserPayPwdReset 独立防爆破，且新支付密码不可与原支付密码相同；
//   - 新支付密码（前端五重 MD5）再经服务端 bcrypt 慢哈希后以 CAS 条件更新落库，避免并发覆盖，当前登录态保持有效。
func (c *MyProfileCont) Page_paypassword(pnctx *pncontext.PnContext) error {
	userId := sysmodels.UserIdOf(pnctx.TokenList)
	if userId == "" {
		return respCode(pnctx, utils.Resp_code_authFail30002)
	}
	var form models.MyPayPasswordForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	acc, err := c.SVC.PayPasswordAccount(pnctx, userId)
	if errors.Is(err, sql.ErrNoRows) {
		return respCode(pnctx, utils.Resp_code_loginFail10002)
	}
	if err != nil {
		return err
	}

	isFirstSet := acc.PayPassword == ""
	if isFirstSet {
		if form.LoginPassword == "" {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, "首次设置支付密码请先输入当前登录密码")
		}
		if acc.Password == "" {
			return pnctx.RespErr(utils.Resp_code_OptFail90002, "账号尚未设置登录密码，请联系管理员处理")
		}
		if !authservice.UserPwdTake(userId) {
			return respCode(pnctx, utils.Resp_code_loginFail10041)
		}
		pwdOK, _ := utils.VerifyPassword(acc.Password, form.LoginPassword)
		if !pwdOK {
			return pnctx.RespErr(utils.Resp_code_OptFail90002, "当前登录密码不正确")
		}
		authservice.UserPwdReset(userId)
	} else {
		if form.OldPayPassword == "" {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, "请输入原支付密码")
		}
		if form.OldPayPassword == form.NewPayPassword {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, "新支付密码不能与原支付密码相同")
		}
		if !authservice.UserPayPwdTake(userId) {
			return respCode(pnctx, utils.Resp_code_loginFail10041)
		}
		pwdOK, _ := utils.VerifyPassword(acc.PayPassword, form.OldPayPassword)
		if !pwdOK {
			return pnctx.RespErr(utils.Resp_code_OptFail90002, "原支付密码不正确")
		}
		authservice.UserPayPwdReset(userId)
		// 兜底核对库内慢哈希，防止同一原密码以不同大小写十六进制形式绕过字面相等检查
		if sameAsOld, _ := utils.VerifyPassword(acc.PayPassword, form.NewPayPassword); sameAsOld {
			return pnctx.RespErr(utils.Resp_code_paramParsel20002, "新支付密码不能与原支付密码相同")
		}
	}

	hashedNew, err := utils.HashPassword(form.NewPayPassword)
	if err != nil {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, err.Error())
	}
	ok, err := c.SVC.SetPayPassword(pnctx, userId, acc.PayPassword, hashedNew)
	if err != nil {
		return err
	}
	if !ok {
		return pnctx.RespErr(utils.Resp_code_OptFail90002, "支付密码刚刚在别处被修改，请刷新后重试")
	}
	if isFirstSet {
		return pnctx.RespOK(nil, "支付密码已设置")
	}
	return pnctx.RespOK(nil, "支付密码已修改")
}

// respCode 按错误码回它对应的提示
func respCode(pnctx *pncontext.PnContext, code int) error {
	return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
}
