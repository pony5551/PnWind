package sysmgr

import (
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
)

// SysAdminCont 管理员管理页的控制器（管理员表 db_sys_admin）
type SysAdminCont struct {
	controller.ControllerBase
	SVC SysAdminService
}

// Page_list 用户列表（分页）
func (c *SysAdminCont) Page_list(pnctx *pncontext.PnContext) error {
	var sParams models.SysAdminSearchParams
	if err := pnctx.Bind(&sParams); err != nil {
		return err
	}
	dataRoot := &SysAdminListRoot{}
	dataRoot.Data.List = []models.SysAdmin{}
	if err := c.SVC.ReadList(pnctx, dataRoot, sParams); err != nil {
		return err
	}
	return pnctx.RespOK(dataRoot.Data, "")
}

// Page_add 新增用户
func (c *SysAdminCont) Page_add(pnctx *pncontext.PnContext) error {
	var form models.SysAdminForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	initPwd, err := c.SVC.Insert(pnctx, &form)
	if err != nil {
		return err
	}
	if initPwd != "" {
		return pnctx.RespOK(fiber.Map{"init_password": initPwd}, "新增用户成功，已生成高强度随机初始密码，请妥善保存。")
	}
	return pnctx.RespOK(nil, "新增用户成功.")
}

// Page_edit 修改用户（不修改密码）
func (c *SysAdminCont) Page_edit(pnctx *pncontext.PnContext) error {
	var form models.SysAdminForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if form.Id <= 0 {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, "id不能为空")
	}
	if err := c.SVC.Update(pnctx, &form); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "修改用户成功.")
}

// Page_del 批量删除用户（逻辑删除）
func (c *SysAdminCont) Page_del(pnctx *pncontext.PnContext) error {
	var dataForm models.DataIdsForm
	if err := pnctx.Bind(&dataForm); err != nil {
		return err
	}
	if err := c.SVC.Delete(pnctx, dataForm.Ids); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "删除用户成功.")
}

// Page_switch 切换用户启用/停用状态（强类型绑定校验）
// 请求体：{ "id": 1, "status": 1 }
func (c *SysAdminCont) Page_switch(pnctx *pncontext.PnContext) error {
	var form models.SysAdminSwitchForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.SwitchState(pnctx, form.Id, *form.Status); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "状态更新成功.")
}

// Page_resetpwd 重置用户的登录密码、二次密码（至少给一个，给了哪个改哪个；强类型绑定校验）
// 请求体：{ "id": 1, "new_pwd": "xxx", "new_pwd2": "yyy" }
func (c *SysAdminCont) Page_resetpwd(pnctx *pncontext.PnContext) error {
	var form models.SysAdminResetPwdForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if form.NewPwd == "" && form.NewPwd2 == "" {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, "新密码不能为空")
	}
	if err := c.SVC.ResetPwd(pnctx, form.Id, form.NewPwd, form.NewPwd2); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "密码重置成功.")
}

// Page_resettotp 重置指定管理员的两步验证（清空 TOTP 密钥与受信浏览器，并吊销其在线会话）
// 请求体：{ "id": 1 }
func (c *SysAdminCont) Page_resettotp(pnctx *pncontext.PnContext) error {
	var form models.SysAdminResetTotpForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.ResetTotp(pnctx, form.Id); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "已重置该管理员的两步验证，对方需重新登录并可在个人中心重新绑定。")
}

// Page_setavatar 保存用户 base64 头像（强类型绑定 + 图片格式白名单校验）
// 请求体：{ "id": 1, "avatar": "data:image/png;base64,..." }
func (c *SysAdminCont) Page_setavatar(pnctx *pncontext.PnContext) error {
	var form models.SysAdminAvatarForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.SetAvatar(pnctx, form.Id, form.Avatar); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "头像保存成功.")
}

// Page_rolelist 获取角色列表（用于前端下拉选择，支持按上级角色 parent_id 过滤）
// 请求体可选：{ "parent_id": 1 }
func (c *SysAdminCont) Page_rolelist(pnctx *pncontext.PnContext) error {
	var form models.ParentIdForm
	if len(pnctx.BodyRaw()) > 0 {
		if err := pnctx.Bind(&form); err != nil {
			return err
		}
	}
	list, err := c.SVC.RoleList(pnctx, form.ParentId)
	if err != nil {
		return err
	}
	return pnctx.RespOK(list, "")
}

// Page_rolesave 保存用户角色分配（强类型绑定校验）
// 请求体：{ "id": 1, "roles": ["code1","code2"] }
func (c *SysAdminCont) Page_rolesave(pnctx *pncontext.PnContext) error {
	var form models.SysAdminRoleSaveForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.RoleSave(pnctx, form.Id, form.Roles); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "角色分配成功.")
}

// Page_deptlist 获取部门列表（用于左侧树及表单下拉）
func (c *SysAdminCont) Page_deptlist(pnctx *pncontext.PnContext) error {
	list, err := c.SVC.DeptList(pnctx)
	if err != nil {
		return err
	}
	return pnctx.RespOK(list, "")
}
