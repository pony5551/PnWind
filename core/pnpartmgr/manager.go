// Package pnpartmgr 分区表管理（只适用于 PostgreSQL）：给按月分区的表提前建好后面几个月的分区，
// 自动清理超过保留期的过期按月分区（默认保留 6 个月，支持按管理器或单表配置，设为 0 关闭），
// 并支持查询分区的大小、行数、最近一次清理和分析的时间。
//
// 主表要先建好（PARTITION BY RANGE，分区键是日期列或时间列；演示表 db_demo_partition 是单独一列日期 created_date），
// 分区的名字是 <表名>_<年月>，例如 db_demo_partition_202611。
// 怎么装配见 main.go：启动时 CheckPartitionsAll 检查一次，再往任务管理器登记一个定时任务每天检查。
// 表名是直接拼进 SQL 的，只能传代码里写死的名字，不要把请求里的值当表名传进来。
//
// 文件职责（manager.go）：管理器构造、保留期并发安全配置（SetKeepMonths/SetTableKeepMonths/GetKeepMonths）、
// 统一巡检入口（CheckPartitions/CheckPartitionsAll）与常驻定时调度循环（RunScheduledTask）。
package pnpartmgr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// DefaultKeepMonths 默认分区保留月数：保留当月及过去 6 个月的按月分区，更早的自动清理。
	DefaultKeepMonths   = 6
	maxKeepMonths       = 1200 // 保留月数上限（100 年），防止日期计算溢出
	partQueryTimeout    = 30 * time.Second
	partDDLTimeout      = 15 * time.Second
	maxPartIdentLen     = 63 // PostgreSQL 标识符最大字节数，避免截断冲突
	partSuffixLen       = 7  // "_YYYYMM" 后缀长度
	maxPartRecurseLevel = 10 // GetPartitions 递归查询最大深度上限
)

// PnPartitionManager 分区管理器（保留期配置并发安全）
type PnPartitionManager struct {
	db              *pgxpool.Pool
	mu              sync.RWMutex
	keepMonths      int            // 默认保留月数（NewPnPartitionManager 默认 6；0 表示关闭默认自动清理）
	tableKeepMonths map[string]int // 按表覆盖的保留月数（key 为小写 "table" 或 "schema.table"；0 表示该表不清理）
}

// NewPnPartitionManager 创建新的分区管理器，默认自动清理超过 6 个月的过期按月分区。
func NewPnPartitionManager(db *pgxpool.Pool) *PnPartitionManager {
	pm := &PnPartitionManager{
		db:         db,
		keepMonths: DefaultKeepMonths,
	}
	if db == nil {
		log.Warnf("NewPnPartitionManager: 传入的数据库连接为空，跳过分区日志表初始化")
		return pm
	}
	// 在结构初始化时创建系统分区日志表
	createLogSQL := `
		CREATE TABLE IF NOT EXISTS db_sys_partition_creation_log (
			id BIGSERIAL PRIMARY KEY,
			partition_name VARCHAR(100) NOT NULL,
			table_name VARCHAR(100) NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`
	ctx, cancel := context.WithTimeout(context.Background(), partDDLTimeout)
	defer cancel()
	_, err := db.Exec(ctx, createLogSQL)
	if err != nil {
		log.Warnf("创建系统分区日志表失败: %v", err)
	} else {
		log.Printf("系统分区日志表初始化完成: db_sys_partition_creation_log")
	}

	return pm
}

// SetKeepMonths 设置管理器默认的分区保留月数：保留当月及过去 months 个月，更早的按月分区在检查时自动清理。
// months <= 0 表示关闭默认自动清理（已通过 SetTableKeepMonths 单独配置的表不受影响）；
// 超过 1200 个月按 1200 个月处理。
func (pm *PnPartitionManager) SetKeepMonths(months int) {
	if pm == nil {
		return
	}
	if months < 0 {
		log.Warnf("SetKeepMonths 收到负数 %d，按 0 处理（关闭默认自动清理）", months)
	}
	keep := clampKeepMonths(months)
	pm.mu.Lock()
	pm.keepMonths = keep
	pm.mu.Unlock()
	if keep == 0 {
		log.Printf("分区管理器默认自动清理已关闭")
	} else {
		log.Printf("分区管理器默认保留月数设为 %d 个月", keep)
	}
}

// SetTableKeepMonths 为指定表单独设置保留月数，优先级高于管理器默认值。
// months <= 0 表示关闭该表的自动清理（永久保留，如订单/财务类分区表）；超过 1200 个月按 1200 个月处理。
// tableName 格式（"table" 或 "schema.table"，不区分大小写）应与后续调用 CheckPartitions 时保持一致。
func (pm *PnPartitionManager) SetTableKeepMonths(tableName string, months int) error {
	if pm == nil {
		return errors.New("分区管理器为空")
	}
	schemaLower, tableLower, err := parseTableIdent(tableName)
	if err != nil {
		log.Errorf("设置表保留月数失败: %v", err)
		return err
	}
	if months < 0 {
		log.Warnf("SetTableKeepMonths(%s) 收到负数 %d，按 0 处理（关闭该表自动清理）", tableName, months)
	}
	key := canonicalTableName(schemaLower, tableLower)
	keep := clampKeepMonths(months)

	pm.mu.Lock()
	if pm.tableKeepMonths == nil {
		pm.tableKeepMonths = make(map[string]int)
	}
	pm.tableKeepMonths[key] = keep
	pm.mu.Unlock()

	if keep == 0 {
		log.Printf("表 %s 已关闭过期分区自动清理", key)
	} else {
		log.Printf("表 %s 分区保留月数设为 %d 个月", key, keep)
	}
	return nil
}

// GetKeepMonths 查询指定表当前生效的保留月数（0 表示关闭自动清理）。
// tableName 为空时返回管理器默认保留月数；非空时优先返回该表的单独配置，未配置则回落为管理器默认值。
func (pm *PnPartitionManager) GetKeepMonths(tableName string) int {
	if pm == nil {
		return 0
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	if tableName != "" {
		if schemaLower, tableLower, err := parseTableIdent(tableName); err == nil {
			key := canonicalTableName(schemaLower, tableLower)
			if v, ok := pm.tableKeepMonths[key]; ok {
				return v
			}
		}
	}
	return pm.keepMonths
}

// CheckPartitions 检查一张表：基础表在不在，补建分区，按保留期自动清理过期分区（默认 6 个月，设为 0 关闭），
// 再把分区的统计信息记进日志。
func (pm *PnPartitionManager) CheckPartitions(tableName string, monthsAhead int, checkPastMonths int) error {
	log.Printf("执行分区检查: %s, %s", tableName, time.Now().Format("2006-01-02 15:04:05"))

	// 确保基础表存在
	err := pm.EnsureBaseTableExists(tableName)
	if err != nil {
		log.Errorf("确保基础表存在失败: %v", err)
		return err
	}

	// 执行分区检查与补建
	result, err := pm.CheckAndCreatePartitions(tableName, monthsAhead, checkPastMonths)
	if err != nil {
		log.Errorf("分区检查失败: %v", err)
		return err
	}
	log.Printf("分区检查完成: %+v", result)

	// 按该表生效的保留月数自动清理过期分区；若保留月数小于 checkPastMonths 则按 checkPastMonths 保护，避免刚补建又立即删除
	var cleanErr error
	if keepMonths := pm.GetKeepMonths(tableName); keepMonths > 0 {
		if keepMonths < checkPastMonths {
			log.Warnf("表 %s 的保留月数(%d)小于检查过去月数(%d)，本次自动清理按 %d 个月保护，避免刚补建的分区被立即删除",
				tableName, keepMonths, checkPastMonths, checkPastMonths)
			keepMonths = checkPastMonths
		}
		schemaLower, tableLower, parseErr := parseTableIdent(tableName)
		if parseErr != nil {
			cleanErr = parseErr
		} else if _, err := pm.cleanupExpiredPartitions(tableName, schemaLower, tableLower, keepMonths, time.Now()); err != nil {
			log.Errorf("清理过期分区失败: %v", err)
			cleanErr = err
		}
	}

	// 获取并记录统计信息（放在清理之后以反映最新分区数量和体积）
	stats, statsErr := pm.GetPartitionStats(tableName)
	if statsErr != nil {
		log.Errorf("分区统计失败: %v", statsErr)
		return errors.Join(cleanErr, statsErr)
	}

	log.Printf("分区统计: %+v", stats)
	return cleanErr
}

// CheckPartitionsAll 逐张表检查分区。一张表出错不影响后面的表（原因 CheckPartitions 已经记进日志）；
// 有表出错时返回错误，里面是每张出错的表和原因
func (pm *PnPartitionManager) CheckPartitionsAll(tableNames []string, monthsAhead int, checkPastMonths int) error {
	var errs []error
	for _, tableName := range tableNames {
		err := pm.CheckPartitions(tableName, monthsAhead, checkPastMonths)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", tableName, err))
		}
	}
	return errors.Join(errs...)
}

// RunScheduledTask 运行定时任务：每隔 interval 检查一次，quit 关闭时返回。
// 它是一个循环，要交给任务管理器当常驻协程运行，进程退出时才会等它做完手上这一次：
//
//	tasks := core.GConfig.Tasks
//	tasks.Go("分区检查", func(ctx context.Context) error {
//		pm.RunScheduledTask(tasks.Quit(), 24*time.Hour, tableNames, 3, 1)
//		return nil
//	})
//
// 想按钟点跑（例如每天 3 点），用任务管理器的定时任务，写法见 main.go
func (pm *PnPartitionManager) RunScheduledTask(quit <-chan struct{}, interval time.Duration, tableNames []string, monthsAhead int, checkPastMonths int) {
	if interval <= 0 {
		log.Errorf("启动定时分区检查任务失败: interval 必须大于 0，实际为 %v", interval)
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Printf("启动定时分区检查任务，间隔: %v, 监控的表: %s", interval, strings.Join(tableNames, ","))

	for {
		select {
		case <-quit:
			return
		case <-ticker.C:
			// 出错的原因 CheckPartitions 已经记进日志，这里不用再记
			_ = pm.CheckPartitionsAll(tableNames, monthsAhead, checkPastMonths)
		}
	}
}
