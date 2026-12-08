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

// respCode 按错误码回它对应的提示
func respCode(pnctx *pncontext.PnContext, code int) error {
	return pnctx.RespErr(code, utils.RespCodeEnum(code).CodeParse())
}
