// 文件职责：普通用户登录辅助服务，负责登录成功后的非关键元数据落库（记录最近登录时间与来源 IP）。
// 账号口令校验、状态检查与失败次数限制统一收敛在 syscore/service/authservice.CheckLogin，本文件不重复实现鉴权规则。
// 线程模型：Fiber 并发请求处理；服务本身无可变共享状态，可安全并发调用。
package sysauth

import (
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
)

// LoginService 用户登录的服务（用户表 db_sys_users）
type LoginService struct {
	pageservice.PageService
}

// Logined 记下这次登录的时间和来源地址。只是给页面看的，调用的地方出错只记日志
func (c *LoginService) Logined(pnctx *pncontext.PnContext, userId, ip string) error {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err := pnctx.DB.ExecContext(ctx, "update db_sys_users set last_login_ip=$1, last_login_at=now() where user_id=$2", ip, userId)
	return err
}
