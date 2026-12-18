package sysmgr

import (
	"context"
	"fmt"
	"slices"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

// SysTokenListService Token列表业务服务层
type SysTokenListService struct {
	pageservice.PageService
}

// SysTokenListListData Token列表分页数据
type SysTokenListListData struct {
	List []SysTokenListListItem `json:"list"`
	models.PageData
}

// SysTokenListListRoot Token列表响应根结构
type SysTokenListListRoot struct {
	Data SysTokenListListData
}

type SysTokenListListItem map[string]interface{}

// ReadList 查询Token列表（分页），接收强类型 *SysTokenListListRoot 并完整向上传播错误。
func (c *SysTokenListService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysTokenListListRoot, params models.SysTokenListSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, offset, normSize, normPage := models.NormalizePage(params.PageSize, params.CurrentPage, models.DefaultPageSize)
	dbParams := map[string]any{
		"pageSize": limit,
		"offset":   offset,
	}

	strWhere := " WHERE (1=1)"
	if params.UserId != "" {
		dbParams["user_id"] = params.UserId
		strWhere += " AND user_id=:user_id"
	}
	if params.UserType > 0 {
		dbParams["user_type"] = params.UserType
		strWhere += " AND user_type=:user_type"
	}
	if params.Ip != "" {
		dbParams["ip"] = utils.EscapeLikeParam(params.Ip)
		strWhere += ` AND ip LIKE :ip ESCAPE '\'`
	}
	// 起止时间带着时区（见 SysTokenListSearchParams），和带时区的 created_at 比的是同一个时刻
	if params.StartTime != "" {
		dbParams["starttime"] = params.StartTime
		strWhere += " AND created_at >= :starttime"
	}
	if params.EndTime != "" {
		dbParams["endtime"] = params.EndTime
		strWhere += " AND created_at <= :endtime"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	strSQL1 := "SELECT COUNT(*) FROM db_sys_tokenlist" + strWhere
	total, err := utils.NamedCount(ctx, pnctx.DB, strSQL1, dbParams)
	if err != nil {
		return err
	}
	dataRoot.Data.Total = total

	strSQL := "SELECT id, token_id, user_type, user_id, ip, created_at, updated_at FROM db_sys_tokenlist" +
		strWhere +
		" ORDER BY id DESC LIMIT :pageSize OFFSET :offset"
	rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		v := models.SysTokenListRow{}
		if err = rows.StructScan(&v); err != nil {
			return err
		}
		mn := SysTokenListListItem{}
		mn["key"] = v.Id
		utils.DbStructToMap(mn, &v, "db")
		dataRoot.Data.List = append(dataRoot.Data.List, mn)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	dataRoot.Data.PageSize = normSize
	dataRoot.Data.CurrentPage = normPage
	return nil
}

// Delete 批量强制下线：在事务内行锁核验目标会话所属权限边界与部门数据范围后删除令牌记录，并在提交后立即断开在线 WebSocket 会话。
// 对管理员令牌（user_type=1），禁止非超级管理员强踢 superadmin、权限高于自身范围的管理员或超出自身 DataScope 的管理员。
func (c *SysTokenListService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var kicked []string
	err := pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := validateTokenKickTargets(ctx, tx, pnctx, ids); err != nil {
			return err
		}
		var derr error
		kicked, derr = utils.DropTokensByTokenRowIDs(ctx, tx, ids...)
		return derr
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}

// validateTokenKickTargets 在事务内校验待强制下线的令牌行权限边界：
//   - superadmin 允许强踢任意会话；
//   - 非 superadmin 遇到 user_type=1（管理员）会话时，禁止强踢 superadmin、受保护高权限管理员（EnsureNotProtectedAdmin），
//     并须满足目标管理员所属部门在操作者 DataScope 内；普通用户（user_type=2）令牌不受管理员部门树约束。
func validateTokenKickTargets(ctx context.Context, q utils.RbacQuerier, pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 || utils.IsSuperAdmin(pnctx) {
		return nil
	}
	type tokenTargetRow struct {
		UserType int16  `db:"user_type"`
		UserId   string `db:"user_id"`
	}
	var targets []tokenTargetRow
	if err := q.SelectContext(ctx, &targets,
		"SELECT user_type, user_id FROM db_sys_tokenlist WHERE id = ANY($1) FOR UPDATE",
		database.Array(ids)); err != nil {
		return err
	}

	var adminUIDs []string
	for _, row := range targets {
		if row.UserType != models.UserTypeAdmin {
			continue
		}
		if row.UserId == utils.SuperAdminUserID {
			return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员会话受保护，无权强制下线")
		}
		if !slices.Contains(adminUIDs, row.UserId) {
			adminUIDs = append(adminUIDs, row.UserId)
		}
	}
	if len(adminUIDs) == 0 {
		return nil
	}

	scope, err := utils.ResolveAdminScope(ctx, q, pnctx)
	if err != nil {
		return err
	}

	type adminTarget struct {
		Id     int64  `db:"id"`
		UserId string `db:"user_id"`
		DeptId int64  `db:"dept_id"`
	}
	var admins []adminTarget
	if err := q.SelectContext(ctx, &admins,
		"SELECT id, user_id, dept_id FROM db_sys_admin WHERE user_id = ANY($1)",
		database.Array(adminUIDs)); err != nil {
		return err
	}
	adminIDs := make([]int64, 0, len(admins))
	foundUIDs := make(map[string]struct{}, len(admins))
	for _, a := range admins {
		adminIDs = append(adminIDs, a.Id)
		foundUIDs[a.UserId] = struct{}{}
	}
	if err := utils.EnsureNotProtectedAdmin(ctx, q, pnctx, adminIDs, true); err != nil {
		return err
	}
	if !scope.Unrestricted {
		for _, uid := range adminUIDs {
			if _, ok := foundUIDs[uid]; !ok {
				return pncontext.NewError(utils.Resp_code_authFail30002, "无权强制下线无法核验部门范围的管理员会话")
			}
		}
		for _, a := range admins {
			if !utils.CheckDeptInScope(scope, a.DeptId) {
				return pncontext.NewError(utils.Resp_code_authFail30002, "无权强制下线超出自身部门范围的管理员")
			}
		}
	}
	return nil
}
