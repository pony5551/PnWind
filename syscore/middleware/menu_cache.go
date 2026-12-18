// 文件职责：鉴权中间件按钮权限元数据（db_sys_menus menu_type=3）的进程内只读快照缓存与主动失效机制。
// 并发安全：
//   - 热路径采用 atomic.Pointer 无锁读取只读快照 map，消除每请求自连接查库；
//   - 缓存未命中或超过 TTL 时通过 menuAuthMu 单飞加载，配合 menuAuthGen 代际版本号防止并发失效期间的过期查询结果回写覆盖。
package middleware

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	authmodels "github.com/pony5551/PnWind/syscore/models"
)

const menuAuthCacheTTL = 30 * time.Second

type menuAuthSnapshot struct {
	db       database.Querier
	items    map[string]authmodels.SysMenuAuth
	loadedAt time.Time
}

var (
	menuAuthCache  atomic.Pointer[menuAuthSnapshot]
	menuAuthGen    atomic.Uint64
	menuAuthMu     sync.Mutex
	menuAuthNowFn  = time.Now
	menuAuthLoader = loadMenuAuthFromDB
)

func init() {
	clustersync.SubscribeDefault(func(ev clustersync.Event) {
		if ev.Topic == clustersync.TopicMenuChanged || ev.Topic == clustersync.TopicReconnect {
			invalidateMenuAuthLocal()
		}
	})
}

func invalidateMenuAuthLocal() {
	menuAuthGen.Add(1)
	menuAuthCache.Store(nil)
}

// InvalidateMenuAuthCache 主动失效按钮权限元数据缓存（本机 0ms 失效并经集群同步总线广播至其他节点）。
// 菜单表发生新增、修改、删除后调用，确保按钮权限与操作日志开关变更立即在鉴权热路径生效。
func InvalidateMenuAuthCache() {
	_ = clustersync.PublishDefault(context.Background(), clustersync.Event{
		Topic: clustersync.TopicMenuChanged,
	})
}

// lookupMenuAuth 查询指定 pageAct（如 m_sysdept:add）对应的按钮权限元数据。
// 优先命中进程内无锁只读快照（TTL 30 秒），未命中或过期时单飞回源加载全量按钮行并构建新快照。
func lookupMenuAuth(ctx context.Context, db database.Querier, pageAct string) (authmodels.SysMenuAuth, bool, error) {
	now := menuAuthNowFn()
	if snap := menuAuthCache.Load(); snap != nil && snap.db == db && now.Sub(snap.loadedAt) < menuAuthCacheTTL {
		item, ok := snap.items[pageAct]
		return item, ok, nil
	}

	menuAuthMu.Lock()
	defer menuAuthMu.Unlock()

	// 二次检查：等待锁期间可能已有其他协程完成了刷新
	now = menuAuthNowFn()
	if snap := menuAuthCache.Load(); snap != nil && snap.db == db && now.Sub(snap.loadedAt) < menuAuthCacheTTL {
		item, ok := snap.items[pageAct]
		return item, ok, nil
	}

	gen := menuAuthGen.Load()
	items, err := menuAuthLoader(ctx, db)
	if err != nil {
		return authmodels.SysMenuAuth{}, false, err
	}
	// 仅在加载期间未发生主动失效时写入缓存，避免并发菜单变更后回写过期快照
	if menuAuthGen.Load() == gen {
		menuAuthCache.Store(&menuAuthSnapshot{
			db:       db,
			items:    items,
			loadedAt: menuAuthNowFn(),
		})
	}
	item, ok := items[pageAct]
	return item, ok, nil
}

// loadMenuAuthFromDB 一次性加载全部按钮行（menu_type=3）及其上级页面标题与路径，用于构建只读快照。
func loadMenuAuthFromDB(ctx context.Context, db database.Querier) (map[string]authmodels.SysMenuAuth, error) {
	rows, err := database.Select[authmodels.SysMenuAuth](ctx, db, `SELECT p.id, p.menu_class, p.title, p.name AS pageact, m.title AS menutitle, m.path AS menupath, p.loged
		FROM db_sys_menus p INNER JOIN db_sys_menus m ON (p.parent_id = m.id)
		WHERE p.menu_type = 3`)
	if err != nil {
		return nil, err
	}
	items := make(map[string]authmodels.SysMenuAuth, len(rows))
	for _, r := range rows {
		if r.PageAct.Valid && r.PageAct.String != "" {
			items[r.PageAct.String] = r
		}
	}
	return items, nil
}
