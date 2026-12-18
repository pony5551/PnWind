package sysmgr

import (
	"runtime"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/sysmgr/models"
)

var processStartTime = time.Now()

// SysDashboardService 工作台统计查询服务。
type SysDashboardService struct {
	pageservice.PageService
}

// DashboardStats 管理员工作台核心指标。
type DashboardStats struct {
	AdminCount  int64 `db:"admin_count"   json:"admin_count"`
	AdminActive int64 `db:"admin_active"  json:"admin_active"`
	UserCount   int64 `db:"user_count"    json:"user_count"`
	UserActive  int64 `db:"user_active"   json:"user_active"`
	OnlineCount int64 `db:"online_count"  json:"online_count"`
	RoleCount   int64 `db:"role_count"    json:"role_count"`
	DeptCount   int64 `db:"dept_count"    json:"dept_count"`
	TodayLogs   int64 `db:"today_logs"    json:"today_logs"`
	TotpEnabled int64 `db:"totp_enabled"  json:"totp_enabled"`
}

// DashboardTrendItem 近 7 日每日操作日志趋势。
type DashboardTrendItem struct {
	Date  string `db:"day"   json:"date"`
	Total int64  `db:"total" json:"total"`
	Auth  int64  `db:"auth"  json:"auth"`
}

// DashboardLogItem 最近审计日志摘要。
type DashboardLogItem struct {
	ID        int64     `db:"id"         json:"id"`
	UserType  int16     `db:"user_type"  json:"user_type"`
	UserID    string    `db:"user_id"    json:"user_id"`
	Type      string    `db:"type"       json:"type"`
	Events    string    `db:"events"     json:"events"`
	Details   string    `db:"details"    json:"details"`
	IP        string    `db:"ip"         json:"ip"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// DashboardRuntime 进程非敏感运行态概览。
type DashboardRuntime struct {
	Version    string    `json:"version"`
	GoVersion  string    `json:"go_version"`
	OS         string    `json:"os"`
	Arch       string    `json:"arch"`
	StartTime  time.Time `json:"start_time"`
	UptimeSec  int64     `json:"uptime_sec"`
	Goroutines int       `json:"goroutines"`
}

// AdminDashboardOverview 管理员工作台完整数据。
type AdminDashboardOverview struct {
	Channel    string               `json:"channel"`
	Stats      DashboardStats       `json:"stats"`
	Trend      []DashboardTrendItem `json:"trend"`
	RecentLogs []DashboardLogItem   `json:"recent_logs"`
	Tasks      []pntask.TaskInfo    `json:"tasks"`
	Runtime    DashboardRuntime     `json:"runtime"`
}

// UserDashboardOverview 普通用户工作台数据（严格仅含本人数据）。
type UserDashboardOverview struct {
	Channel     string             `json:"channel"`
	UserID      string             `json:"user_id"`
	Name        string             `json:"name"`
	LastLoginIP string             `json:"last_login_ip"`
	LastLoginAt *time.Time         `json:"last_login_at"`
	CreatedAt   time.Time          `json:"created_at"`
	RecentLogs  []DashboardLogItem `json:"recent_logs"`
}

// AdminOverview 查询管理员工作台真实统计、近 7 天审计趋势、近期日志、后台定时任务与运行态。
func (s *SysDashboardService) AdminOverview(pnctx *pncontext.PnContext) (*AdminDashboardOverview, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	out := &AdminDashboardOverview{
		Channel:    "admin",
		Trend:      make([]DashboardTrendItem, 0, 7),
		RecentLogs: make([]DashboardLogItem, 0, 10),
		Tasks:      make([]pntask.TaskInfo, 0),
	}

	// 单次往返汇总核心计数，避免 8 次串行 COUNT
	statsSQL := `
SELECT
	(SELECT COUNT(*) FROM db_sys_admin WHERE deleted_at IS NULL)                                       AS admin_count,
	(SELECT COUNT(*) FROM db_sys_admin WHERE deleted_at IS NULL AND status = 1)                        AS admin_active,
	(SELECT COUNT(*) FROM db_sys_admin WHERE deleted_at IS NULL AND totp_secret <> '')                 AS totp_enabled,
	(SELECT COUNT(*) FROM db_sys_users WHERE deleted_at IS NULL)                                       AS user_count,
	(SELECT COUNT(*) FROM db_sys_users WHERE deleted_at IS NULL AND status = 1)                        AS user_active,
	(SELECT COUNT(*) FROM db_sys_tokenlist)                                                            AS online_count,
	(SELECT COUNT(*) FROM db_sys_role WHERE parent_id <> 0)                                            AS role_count,
	(SELECT COUNT(*) FROM db_sys_dept)                                                                 AS dept_count,
	(SELECT COUNT(*) FROM db_sys_logopt WHERE created_at >= date_trunc('day', CURRENT_TIMESTAMP))      AS today_logs`
	if err := pnctx.DB.GetContext(ctx, &out.Stats, statsSQL); err != nil {
		return nil, err
	}

	// 近 7 天操作日志与认证安全事件每日趋势
	trendSQL := `
WITH days AS (
	SELECT generate_series(
		date_trunc('day', CURRENT_TIMESTAMP) - interval '6 days',
		date_trunc('day', CURRENT_TIMESTAMP),
		interval '1 day'
	) AS d
)
SELECT
	to_char(days.d, 'MM-DD') AS day,
	COALESCE(COUNT(l.id), 0) AS total,
	COALESCE(COUNT(l.id) FILTER (WHERE l.type = '认证安全'), 0) AS auth
FROM days
LEFT JOIN db_sys_logopt l
	ON l.created_at >= days.d AND l.created_at < days.d + interval '1 day'
GROUP BY days.d
ORDER BY days.d ASC`
	if err := pnctx.DB.SelectContext(ctx, &out.Trend, trendSQL); err != nil {
		return nil, err
	}

	// 最近 10 条操作审计动态
	logsSQL := `
SELECT id, user_type, user_id, type, events, details, ip, created_at
FROM db_sys_logopt
ORDER BY id DESC
LIMIT 10`
	if err := pnctx.DB.SelectContext(ctx, &out.RecentLogs, logsSQL); err != nil {
		return nil, err
	}

	app := pnctx.App
	if app == nil {
		app = core.GConfig
	}
	version := "2.0.0"
	if app != nil {
		if app.ServerVersion != "" {
			version = app.ServerVersion
		}
		if app.Tasks != nil {
			out.Tasks = app.Tasks.GetAllTasks()
		}
	}
	out.Runtime = DashboardRuntime{
		Version:    version,
		GoVersion:  runtime.Version(),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		StartTime:  processStartTime,
		UptimeSec:  int64(time.Since(processStartTime).Seconds()),
		Goroutines: runtime.NumGoroutine(),
	}
	return out, nil
}

// UserOverview 查询普通用户本人工作台概览（严格只查本人记录）。
func (s *SysDashboardService) UserOverview(pnctx *pncontext.PnContext) (*UserDashboardOverview, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	userID := models.UserIdOf(pnctx.TokenList)
	out := &UserDashboardOverview{
		Channel:    "user",
		UserID:     userID,
		RecentLogs: make([]DashboardLogItem, 0, 10),
	}

	type userBrief struct {
		Name        string     `db:"name"`
		LastLoginIP string     `db:"last_login_ip"`
		LastLoginAt *time.Time `db:"last_login_at"`
		CreatedAt   time.Time  `db:"created_at"`
	}
	var u userBrief
	if err := pnctx.DB.GetContext(ctx, &u,
		`SELECT name, last_login_ip, last_login_at, created_at FROM db_sys_users WHERE user_id = $1 AND deleted_at IS NULL`,
		userID,
	); err == nil {
		out.Name = u.Name
		out.LastLoginIP = u.LastLoginIP
		out.LastLoginAt = u.LastLoginAt
		out.CreatedAt = u.CreatedAt
	}

	if err := pnctx.DB.SelectContext(ctx, &out.RecentLogs, `
SELECT id, user_type, user_id, type, events, details, ip, created_at
FROM db_sys_logopt
WHERE user_type = $1 AND user_id = $2
ORDER BY id DESC
LIMIT 10`, models.UserTypeUser, userID); err != nil {
		return nil, err
	}
	return out, nil
}
