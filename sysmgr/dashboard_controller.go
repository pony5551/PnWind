// 文件职责：工作台真实概览接口（/web/sysmgr/dashboard/overview），按登录通道严格隔离：
//   - 管理员（user_type=1）返回系统核心统计、近 7 日操作趋势、最近 10 条审计日志、内核定时任务状态与运行态概览；
//   - 普通用户（user_type=2）仅返回本人账号概览与本人最近 10 条安全记录，严禁暴露管理员统计与系统运维信息。
package sysmgr

import (
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysDashboardCont 工作台真实统计控制器。
type SysDashboardCont struct {
	controller.ControllerBase
	SVC SysDashboardService
}

// Page_overview 返回当前登录身份对应的真实工作台数据。
func (c *SysDashboardCont) Page_overview(pnctx *pncontext.PnContext) error {
	if pnctx.TokenList == nil {
		return pnctx.RespErr(utils.Resp_code_loginFail10010, utils.RespCodeEnum(utils.Resp_code_loginFail10010).CodeParse())
	}
	if pnctx.TokenList.GetUserType() == models.UserTypeAdmin {
		data, err := c.SVC.AdminOverview(pnctx)
		if err != nil {
			return err
		}
		return pnctx.RespOK(data, "")
	}
	data, err := c.SVC.UserOverview(pnctx)
	if err != nil {
		return err
	}
	return pnctx.RespOK(data, "")
}
