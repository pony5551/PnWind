package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/clustersync"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pnmigrate"
	"github.com/pony5551/PnWind/core/router"
)

// App 是 PnWind 应用容器类型（SysConfig 的类型别名）。
// 下游业务项目以 Go Module 方式引入 PnWind 时，既可使用 core.NewApp() 显式装配，
// 也可继续兼容既有 core.GConfig / core.Boot 写法，二者完全互通。
type App = SysConfig

// NewApp 创建一份带安全默认值的新应用容器实例（不触碰全局 GConfig）。
func NewApp() *App {
	return NewSysConfig()
}

// Use 按顺序注册一个或多个业务模块。模块名为空或重名时直接 panic，在启动期暴露装配冲突。
func (c *SysConfig) Use(mods ...Module) *SysConfig {
	if c == nil {
		return nil
	}
	for _, m := range mods {
		if m == nil {
			continue
		}
		name := strings.TrimSpace(m.Name())
		if name == "" {
			panic("core.App.Use: 模块名称不能为空")
		}
		for _, existing := range c.Modules {
			if existing.Name() == name {
				panic(fmt.Sprintf("core.App.Use: 模块 %q 重复注册", name))
			}
		}
		c.Modules = append(c.Modules, m)
	}
	return c
}

// Run 启动应用并阻塞至优雅退出完成，等价于 core.Boot(c, exitFn)。
func (c *SysConfig) Run(exitFn func() error) error {
	return Boot(c, exitFn)
}

// CacheStore 返回当前应用实例关联的键值缓存（未显式设置时回退到全局默认内存缓存）。
func (c *SysConfig) CacheStore() cache.Store {
	if c != nil && c.Cache != nil {
		return c.Cache
	}
	return cache.Default()
}

// SetCache 为应用实例设置自定义缓存实现（如 Redis 适配器）；当操作全局 GConfig 时同步更新 cache.Default。
func (c *SysConfig) SetCache(s cache.Store) *SysConfig {
	if s == nil {
		s = cache.NewMemoryStore(0)
	}
	if c != nil {
		c.Cache = s
		if c == GConfig {
			cache.SetDefault(s)
		}
	}
	return c
}

// ClusterSyncBus 返回当前应用实例关联的集群失效广播总线（未显式设置时回退到全局默认单机总线）。
func (c *SysConfig) ClusterSyncBus() clustersync.Bus {
	if c != nil && c.ClusterSync != nil {
		return c.ClusterSync
	}
	return clustersync.Default()
}

// SetClusterSync 为应用实例设置集群同步总线（如 PGNotifyBus 或外接 Redis Pub/Sub 适配器）；
// 当操作全局 GConfig 时同步更新 clustersync.Default。
func (c *SysConfig) SetClusterSync(b clustersync.Bus) *SysConfig {
	if b == nil {
		b = clustersync.NewLocalBus()
	}
	if c != nil {
		c.ClusterSync = b
		if c == GConfig {
			clustersync.SetDefault(b)
		}
	}
	return c
}

// collectMigrations 汇总附加迁移源与所有已注册模块提供的迁移源。
func (c *SysConfig) collectMigrations(extra ...pnmigrate.Source) []pnmigrate.Source {
	sources := make([]pnmigrate.Source, 0, len(extra)+len(c.Modules))
	sources = append(sources, extra...)
	for _, m := range c.Modules {
		if mp, ok := m.(MigrationProvider); ok {
			sources = append(sources, mp.Migrations()...)
		}
	}
	return sources
}

// RunMigrations 在主库（db1）上按命名空间顺序执行全部待应用迁移。
func (c *SysConfig) RunMigrations(ctx context.Context, extra ...pnmigrate.Source) ([]pnmigrate.Migration, error) {
	db, err := c.GetMainDB()
	if err != nil {
		return nil, err
	}
	return pnmigrate.NewRunner(db, c.collectMigrations(extra...)...).Up(ctx)
}

// BaselineMigrations 将主库中未登记的迁移记录为已应用（不执行 SQL），供存量库平滑接入。
func (c *SysConfig) BaselineMigrations(ctx context.Context, extra ...pnmigrate.Source) ([]pnmigrate.Migration, error) {
	db, err := c.GetMainDB()
	if err != nil {
		return nil, err
	}
	return pnmigrate.NewRunner(db, c.collectMigrations(extra...)...).Baseline(ctx)
}

// MigrationStatus 查询所有已注册命名空间迁移在主库中的状态与校验和匹配情况。
func (c *SysConfig) MigrationStatus(ctx context.Context, extra ...pnmigrate.Source) ([]pnmigrate.StatusItem, error) {
	db, err := c.GetMainDB()
	if err != nil {
		return nil, err
	}
	return pnmigrate.NewRunner(db, c.collectMigrations(extra...)...).Status(ctx)
}

// ApplyConfig 将已加载的配置文件（c.Conf）与 PNWIND_* 环境变量覆盖统一应用到基础架构字段，
// 并按需初始化日志目录、保留天数及单路文件写入开关。
// 环境变量优先级高于配置文件，便于容器化与生产环境做到凭据零落盘。
func (c *SysConfig) ApplyConfig() error {
	if c == nil {
		return errors.New("应用配置实例为空")
	}

	c.DeviceId = c.ConfigInt64("DeviceId", "PNWIND_DEVICE_ID", c.DeviceId)
	if c.DeviceId < 0 || c.DeviceId > 1023 {
		return fmt.Errorf("DeviceId 必须在 0～1023 之间，当前值: %d", c.DeviceId)
	}
	c.ServerAddr = c.ConfigString("ServerAddr", "PNWIND_SERVER_ADDR", c.ServerAddr)
	c.ProxyProtocol = c.ConfigBool("ProxyProtocol", "PNWIND_PROXY_PROTOCOL", c.ProxyProtocol)
	c.ProxyTrusted = c.ConfigStringSlice("ProxyTrusted", "PNWIND_PROXY_TRUSTED", c.ProxyTrusted)
	c.TrustProxyHeader = c.ConfigString("TrustProxyHeader", "PNWIND_TRUST_PROXY_HEADER", c.TrustProxyHeader)
	c.TrustedProxies = c.ConfigStringSlice("TrustedProxies", "PNWIND_TRUSTED_PROXIES", c.TrustedProxies)
	c.PprofAddr = c.ConfigString("PprofAddr", "PNWIND_PPROF_ADDR", c.PprofAddr)
	c.SysApiEnabled = c.ConfigBool("SysApiEnabled", "PNWIND_SYS_API_ENABLED", c.SysApiEnabled)
	c.OpenDataDelete = c.ConfigBool("OpenDataDelete", "PNWIND_OPEN_DATA_DELETE", c.OpenDataDelete)
	c.Debug = c.ConfigBool("Debug", "PNWIND_DEBUG", c.Debug)
	c.AutoMigrate = c.ConfigBool("AutoMigrate", "PNWIND_AUTO_MIGRATE", c.AutoMigrate)
	c.ClusterSyncMode = strings.ToLower(strings.TrimSpace(c.ConfigString("ClusterSync", "PNWIND_CLUSTER_SYNC", c.ClusterSyncMode)))

	c.LogDir = c.ConfigString("LogDir", "PNWIND_LOG_DIR", c.LogDir)
	c.LogFileOnly = c.ConfigBool("LogFileOnly", "PNWIND_LOG_FILE_ONLY", c.LogFileOnly)
	c.LogKeepDays = c.ConfigInt("LogKeepDays", "PNWIND_LOG_KEEP_DAYS", c.LogKeepDays)

	if mb := c.ConfigInt("BodyLimitMB", "PNWIND_BODY_LIMIT_MB", 0); mb > 0 {
		c.Fiber.BodyLimit = mb * 1024 * 1024
	}
	if sec := c.ConfigInt("ReadTimeoutSec", "PNWIND_READ_TIMEOUT_SEC", 0); sec > 0 {
		c.Fiber.ReadTimeout = time.Duration(sec) * time.Second
	}
	if sec := c.ConfigInt("WriteTimeoutSec", "PNWIND_WRITE_TIMEOUT_SEC", 0); sec > 0 {
		c.Fiber.WriteTimeout = time.Duration(sec) * time.Second
	}
	if sec := c.ConfigInt("IdleTimeoutSec", "PNWIND_IDLE_TIMEOUT_SEC", 0); sec > 0 {
		c.Fiber.IdleTimeout = time.Duration(sec) * time.Second
	}

	if c.ProxyProtocol {
		// 开启 PROXY 协议时自动将精确本机环回地址加入可信代理清单（去重），方便本机健康探活与调试
		for _, lo := range []string{"127.0.0.1/32", "::1"} {
			if !containsString(c.ProxyTrusted, lo) {
				c.ProxyTrusted = append(c.ProxyTrusted, lo)
			}
		}
	}

	if err := log.SetDir(c.LogDir); err != nil {
		return err
	}
	if c.Debug {
		log.InitZapLog(true)
	}
	if lvl := c.ConfigString("LogLevel", "PNWIND_LOG_LEVEL", ""); lvl != "" {
		if err := log.SetLevelString(lvl); err != nil {
			return err
		}
	}
	log.SetFileOnly(c.LogFileOnly)
	log.SetKeepDays(c.LogKeepDays)
	return nil
}

// RouterConfigs 读取路由分组配置：优先读取规范拼写 LoadRouters，未配置时平滑回退读取 LoadRuters。
// 若两者均未配置，返回空切片且不报错，由调用方决定是否使用默认分组。
func (c *SysConfig) RouterConfigs() ([]router.RouterItem, error) {
	if c == nil || c.Conf == nil {
		return nil, nil
	}
	key := ""
	switch {
	case c.Conf.IsSet("LoadRouters"):
		key = "LoadRouters"
	case c.Conf.IsSet("LoadRuters"):
		key = "LoadRuters"
	default:
		return nil, nil
	}
	var items []router.RouterItem
	if err := c.Conf.UnmarshalKey(key, &items); err != nil {
		return nil, fmt.Errorf("%s 配置出错: %w", key, err)
	}
	return items, nil
}

// ConfigString 读取字符串配置项，优先级：环境变量 envKey > 配置文件 confKey > 默认值 fallback。
func (c *SysConfig) ConfigString(confKey, envKey, fallback string) string {
	if envKey != "" {
		if v, ok := os.LookupEnv(envKey); ok {
			return v
		}
	}
	if c != nil && c.Conf != nil && confKey != "" && c.Conf.IsSet(confKey) {
		return c.Conf.GetString(confKey)
	}
	return fallback
}

// ConfigInt 读取整数配置项，优先级：环境变量 envKey > 配置文件 confKey > 默认值 fallback。
func (c *SysConfig) ConfigInt(confKey, envKey string, fallback int) int {
	if envKey != "" {
		if raw, ok := os.LookupEnv(envKey); ok && strings.TrimSpace(raw) != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				return n
			}
		}
	}
	if c != nil && c.Conf != nil && confKey != "" && c.Conf.IsSet(confKey) {
		return c.Conf.GetInt(confKey)
	}
	return fallback
}

// ConfigInt64 读取 64 位整数配置项，优先级：环境变量 envKey > 配置文件 confKey > 默认值 fallback。
func (c *SysConfig) ConfigInt64(confKey, envKey string, fallback int64) int64 {
	if envKey != "" {
		if raw, ok := os.LookupEnv(envKey); ok && strings.TrimSpace(raw) != "" {
			if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
				return n
			}
		}
	}
	if c != nil && c.Conf != nil && confKey != "" && c.Conf.IsSet(confKey) {
		return c.Conf.GetInt64(confKey)
	}
	return fallback
}

// ConfigBool 读取布尔配置项，优先级：环境变量 envKey > 配置文件 confKey > 默认值 fallback。
func (c *SysConfig) ConfigBool(confKey, envKey string, fallback bool) bool {
	if envKey != "" {
		if raw, ok := os.LookupEnv(envKey); ok && strings.TrimSpace(raw) != "" {
			if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
				return b
			}
		}
	}
	if c != nil && c.Conf != nil && confKey != "" && c.Conf.IsSet(confKey) {
		return c.Conf.GetBool(confKey)
	}
	return fallback
}

// ConfigStringSlice 读取字符串切片配置项（环境变量按逗号分隔），优先级：环境变量 envKey > 配置文件 confKey > 默认值 fallback。
func (c *SysConfig) ConfigStringSlice(confKey, envKey string, fallback []string) []string {
	if envKey != "" {
		if raw, ok := os.LookupEnv(envKey); ok {
			parts := strings.Split(raw, ",")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				if s := strings.TrimSpace(p); s != "" {
					out = append(out, s)
				}
			}
			return out
		}
	}
	if c != nil && c.Conf != nil && confKey != "" && c.Conf.IsSet(confKey) {
		return c.Conf.GetStringSlice(confKey)
	}
	return fallback
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
