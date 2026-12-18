// Package session 提供统一的在线会话令牌存取中心（SessionStore）：
//   - L1 16 分片内存只读缓存（TypedCache[tokenID, *Principal]），命中时 ~200ns 零 DB RTT、零反序列化；
//   - Principal 加载时预构建 O(1) PermMap 权限索引并顺带关联管理员 dept_id，消除热路径 O(N) 扫描与 DataScope 额外查库；
//   - 外接 Redis 等分布式 cache.Store 时自动启用 L2 缓存；
//   - 活跃时间（updated_at/ip）改由有界去重异步缓冲批量 UNNEST 刷盘（touch.go），消除高并发同行 UPDATE 锁竞争；
//   - 通过 core/clustersync 三模式同步总线（单机 0ms / 可选 PG LISTEN-NOTIFY <5ms / 外接 Redis Pub-Sub）实现集群一致吊销与踢线。
package session

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/models"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/singleflight"
)

const (
	// DefaultTTL 会话 L1 缓存有效期：配合主动吊销事件保障实时性，同时作为断联兜底上限。
	DefaultTTL        = 60 * time.Second
	defaultMaxEntries = 50000
	l2KeyPrefix       = "pnwind:session:tok:"
)

// Principal 表示已通过令牌核验的只读不可变认证主体。
// 除 lastTouchUnix / lastIP 用于 1 分钟活跃刷新节流外，其余所有字段在构造后均不可修改，支持零锁并发读取。
type Principal struct {
	Token   models.SysTokenList
	PermMap map[string]struct{}
	DeptID  int64
	HasDept bool

	touchMu       sync.RWMutex
	lastTouchUnix int64
	lastIP        string
}

// NewPrincipal 从令牌行与可选管理员部门信息构建只读 Principal（预建 O(1) PermMap）。
func NewPrincipal(tk models.SysTokenList, deptID int64, hasDept bool) *Principal {
	pm := make(map[string]struct{}, len(tk.UserMenuSet))
	for _, k := range tk.UserMenuSet {
		pm[k] = struct{}{}
	}
	return &Principal{
		Token:         tk,
		PermMap:       pm,
		DeptID:        deptID,
		HasDept:       hasDept,
		lastTouchUnix: tk.UpdatedAt.Unix(),
		lastIP:        tk.Ip,
	}
}

// 实现 pncontext.TokenInfo 接口。
func (p *Principal) GetUserId() string  { return p.Token.UserId }
func (p *Principal) GetUserType() int16 { return p.Token.UserType }
func (p *Principal) GetRoles() []string { return p.Token.Roles }

// 实现 models.PermChecker 接口：热路径 O(1) 权限键查找。
func (p *Principal) HasPerm(perm string) bool {
	if p == nil {
		return false
	}
	_, ok := p.PermMap[perm]
	return ok
}

func (p *Principal) MenuSetSlice() []string {
	if p == nil {
		return nil
	}
	return p.Token.UserMenuSet
}

// 实现 models.DeptAware 接口：供 DataScope 免查 db_sys_admin 直接取得管理员所属部门。
func (p *Principal) GetDeptID() (int64, bool) {
	if p == nil || !p.HasDept {
		return 0, false
	}
	return p.DeptID, true
}

func (p *Principal) MenuClass() int16   { return p.Token.MenuClass() }
func (p *Principal) IsSuperAdmin() bool { return p.Token.IsSuperAdmin() }

// TokenSnapshot 实现 models.TokenProvider，兼容需要读取完整 SysTokenList 快照的调用方。
func (p *Principal) TokenSnapshot() *models.SysTokenList {
	if p == nil {
		return nil
	}
	return &p.Token
}

// shouldTouch 检查是否达到 1 分钟活跃刷新节流阈值或 IP 发生变化；命中时原子推进内存时间戳防并发重复入队。
func (p *Principal) shouldTouch(ip string, now time.Time) bool {
	if p == nil {
		return false
	}
	nowUnix := now.Unix()
	p.touchMu.RLock()
	same := p.lastIP == ip && nowUnix-p.lastTouchUnix < int64(touchThrottle/time.Second)
	p.touchMu.RUnlock()
	if same {
		return false
	}
	p.touchMu.Lock()
	defer p.touchMu.Unlock()
	if p.lastIP == ip && nowUnix-p.lastTouchUnix < int64(touchThrottle/time.Second) {
		return false
	}
	p.lastIP = ip
	p.lastTouchUnix = nowUnix
	return true
}

// cachedPrincipal 用于外接 Redis 等 L2 cache.Store 的紧凑序列化载体。
type cachedPrincipal struct {
	Token   models.SysTokenList `json:"token"`
	DeptID  int64               `json:"dept_id"`
	HasDept bool                `json:"has_dept"`
}

// tokenRowWithDept 是单次 LEFT JOIN 联查令牌行与管理员部门 ID 的扫描结构体。
type tokenRowWithDept struct {
	models.SysTokenList
	DeptID  int64 `db:"dept_id"`
	HasDept bool  `db:"has_dept"`
}

// Store 托管在线令牌的 L1/L2 缓存、活跃时间异步刷盘及跨节点失效联动。
//
// 内存与并发安全约定：
//   - 不再额外维护可能随 TTL/容量淘汰持续残留的独立倒排 map，按用户吊销直接对有界 16 分片 L1 执行 DeleteFunc，
//     既彻底杜绝倒排索引无界泄漏，又消除 Lookup 热路径额外加锁；
//   - revokeGen 为全局单调吊销代际号：每次本地/集群失效或清空先递增 revokeGen，Lookup 回源前采样代际号，
//     仅当加载期间未发生任何吊销（revokeGen 未变化）时才回写 L1/L2，彻底封堵“冷回源旧快照覆盖并发吊销”的令牌复活竞态。
type Store struct {
	l1  *cache.TypedCache[string, *Principal]
	ttl time.Duration

	sf        singleflight.Group
	revokeGen atomic.Uint64

	touch *touchBuffer
}

var defaultStore atomic.Pointer[Store]

func init() {
	s := NewStore(defaultMaxEntries, DefaultTTL)
	defaultStore.Store(s)
	clustersync.SubscribeDefault(func(ev clustersync.Event) {
		if cur := defaultStore.Load(); cur != nil {
			cur.handleClusterEvent(ev)
		}
	})
}

// Default 返回进程全局默认会话中心。
func Default() *Store {
	if s := defaultStore.Load(); s != nil {
		return s
	}
	s := NewStore(defaultMaxEntries, DefaultTTL)
	defaultStore.Store(s)
	return s
}

// NewStore 创建独立会话中心实例（单测可使用独立实例隔离）。
func NewStore(maxEntries int, ttl time.Duration) *Store {
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Store{
		l1:    cache.NewStringTypedCache[*Principal](maxEntries),
		ttl:   ttl,
		touch: newTouchBuffer(),
	}
}

// Lookup 按 tokenID 解析只读认证主体：优先命中 L1 内存分片缓存，未命中时经 singleflight 查 L2（外接 Redis）与 PostgreSQL。
// 令牌不存在时返回 pgx.ErrNoRows（可用 database.IsNoRows 判断）。
// 回源前后比对 revokeGen 代际号：若回源期间并发触发了吊销/清空，则拒绝将潜在旧快照写回 L1/L2，防止已吊销会话复活。
func (s *Store) Lookup(ctx context.Context, db database.Querier, tokenID string) (*Principal, error) {
	if tokenID == "" {
		return nil, pgx.ErrNoRows
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if p, ok := s.l1.Get(tokenID); ok && p != nil {
		return p, nil
	}
	ch := s.sf.DoChan(tokenID, func() (any, error) {
		if p, ok := s.l1.Get(tokenID); ok && p != nil {
			return p, nil
		}
		// 采样当前吊销代际号；任何并发失效都会在删缓存前先递增 revokeGen
		gen := s.revokeGen.Load()

		// 脱离首个请求取消链但保留严格 10s 上限，防止首个客户端断开连带取消 singleflight 合并等待的其余请求
		qCtx, qCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer qCancel()

		// 若接入了外部分布式缓存（如 Redis），优先尝试 L2
		l2 := cache.Default()
		useL2 := !cache.IsLocalStore(l2)
		if useL2 {
			if cp, ok := cache.GetJSON[cachedPrincipal](qCtx, l2, l2KeyPrefix+tokenID); ok {
				p := NewPrincipal(cp.Token, cp.DeptID, cp.HasDept)
				if s.revokeGen.Load() == gen {
					s.l1.Set(tokenID, p, s.ttl)
				}
				return p, nil
			}
		}

		row, err := database.Get[tokenRowWithDept](qCtx, db, `SELECT t.id, t.token_id, t.user_type, t.user_id, t.roles, t.menuset, t.ip, t.created_at, t.updated_at,
			COALESCE(a.dept_id, 0) AS dept_id,
			(a.user_id IS NOT NULL) AS has_dept
			FROM db_sys_tokenlist t
			LEFT JOIN db_sys_admin a ON t.user_type = 1 AND a.user_id = t.user_id AND a.deleted_at IS NULL
			WHERE t.token_id = $1`, tokenID)
		if err != nil {
			return nil, err
		}
		p := NewPrincipal(row.SysTokenList, row.DeptID, row.HasDept)
		// 仅当回源窗口内未发生任何吊销时才回填 L1/L2，防止并发踢线/登出后旧快照写回缓存复活 60s
		if s.revokeGen.Load() == gen {
			s.l1.Set(tokenID, p, s.ttl)
			if useL2 {
				_ = cache.SetJSON(qCtx, l2, l2KeyPrefix+tokenID, cachedPrincipal{
					Token:   row.SysTokenList,
					DeptID:  row.DeptID,
					HasDept: row.HasDept,
				}, s.ttl)
			}
		}
		return p, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		p, _ := res.Val.(*Principal)
		return p, nil
	}
}

func (s *Store) evictLocalTokens(tokenIDs ...string) {
	if len(tokenIDs) == 0 {
		return
	}
	// 先推进吊销代际号，确保此刻尚未完成回源的并发 Lookup 均无法将旧快照回填 L1
	s.revokeGen.Add(1)
	s.l1.Delete(tokenIDs...)
	s.touch.discard(tokenIDs...)
}

// evictLocalUsers 清除指定用户在本节点 L1 中缓存的全部令牌与待刷活跃时间，并返回被移除的 tokenID 列表（供外接 L2 联动删除）。
func (s *Store) evictLocalUsers(userIDs ...string) []string {
	if len(userIDs) == 0 {
		return nil
	}
	// 先推进吊销代际号，阻断正在途中的回源请求回填已被吊销用户的旧令牌
	s.revokeGen.Add(1)
	uidSet := make(map[string]struct{}, len(userIDs))
	for _, uid := range userIDs {
		if uid != "" {
			uidSet[uid] = struct{}{}
		}
	}
	if len(uidSet) == 0 {
		return nil
	}
	var tids []string
	s.l1.DeleteFunc(func(tid string, p *Principal) bool {
		if p == nil {
			return false
		}
		if _, hit := uidSet[p.Token.UserId]; hit {
			tids = append(tids, tid)
			return true
		}
		return false
	})
	if len(tids) > 0 {
		s.touch.discard(tids...)
	}
	return tids
}

// ClearLocal 清空本节点全部会话 L1 缓存（用于单测或重连兜底），并推进吊销代际号阻断在途回源旧快照回写。
func (s *Store) ClearLocal() {
	s.revokeGen.Add(1)
	s.l1.Clear()
}

// InvalidateTokens 主动失效指定 tokenID 列表（同步删 L1/L2 并向集群广播）。
func (s *Store) InvalidateTokens(ctx context.Context, tokenIDs ...string) {
	if len(tokenIDs) == 0 {
		return
	}
	l2 := cache.Default()
	useL2 := !cache.IsLocalStore(l2)
	keys := make([]string, 0, len(tokenIDs))
	l2Keys := make([]string, 0, len(tokenIDs))
	for _, tid := range tokenIDs {
		if tid == "" {
			continue
		}
		keys = append(keys, "t:"+tid)
		if useL2 {
			l2Keys = append(l2Keys, l2KeyPrefix+tid)
		}
	}
	if len(keys) == 0 {
		return
	}
	// 先 0ms 失效本节点 L1 并推进 revokeGen（防止外部自定义异步 ClusterSync 总线存在回环窗口）
	s.evictLocalTokens(tokenIDs...)
	if useL2 && len(l2Keys) > 0 {
		l2.Delete(ctx, l2Keys...)
	}
	if s != defaultStore.Load() {
		return
	}
	_ = clustersync.PublishDefault(ctx, clustersync.Event{
		Topic: clustersync.TopicSessionRevoke,
		Keys:  keys,
	})
}

// InvalidateUsers 主动失效指定用户 ID 列表在全集群的会话缓存（可选 kickWS 决定是否触发跨节点踢断 WS）。
//   - kickWS=true：用于登出、顶号、禁用、改角色、强踢下线；
//   - kickWS=false：用于仅刷新管理员 dept_id 等元信息，不踢断在线连接。
func (s *Store) InvalidateUsers(ctx context.Context, kickWS bool, userIDs ...string) {
	if len(userIDs) == 0 {
		return
	}
	prefix := "r:" // refresh-only
	if kickWS {
		prefix = "u:" // revoke + kick WS
	}
	// 先 0ms 摘除本节点 L1 对应令牌并推进 revokeGen；若存在外部 L2 缓存则联动删除对应键
	evicted := s.evictLocalUsers(userIDs...)
	l2 := cache.Default()
	if !cache.IsLocalStore(l2) && len(evicted) > 0 {
		l2Keys := make([]string, 0, len(evicted))
		for _, tid := range evicted {
			l2Keys = append(l2Keys, l2KeyPrefix+tid)
		}
		l2.Delete(ctx, l2Keys...)
	}

	if s != defaultStore.Load() {
		return
	}
	keys := make([]string, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid != "" {
			keys = append(keys, prefix+uid)
		}
	}
	if len(keys) == 0 {
		return
	}
	_ = clustersync.PublishDefault(ctx, clustersync.Event{
		Topic: clustersync.TopicSessionRevoke,
		Keys:  keys,
	})
}

func (s *Store) handleClusterEvent(ev clustersync.Event) {
	switch ev.Topic {
	case clustersync.TopicReconnect:
		s.ClearLocal()
	case clustersync.TopicSessionRevoke:
		if len(ev.Keys) == 0 {
			s.ClearLocal()
			return
		}
		var tokens, users, kickUsers []string
		for _, k := range ev.Keys {
			switch {
			case strings.HasPrefix(k, "t:"):
				tokens = append(tokens, strings.TrimPrefix(k, "t:"))
			case strings.HasPrefix(k, "u:"):
				uid := strings.TrimPrefix(k, "u:")
				users = append(users, uid)
				kickUsers = append(kickUsers, uid)
			case strings.HasPrefix(k, "r:"):
				users = append(users, strings.TrimPrefix(k, "r:"))
			}
		}
		if len(tokens) > 0 {
			s.evictLocalTokens(tokens...)
		}
		if len(users) > 0 {
			s.evictLocalUsers(users...)
		}
		// 统一广播会话吊销事件给本节点所有监听方（含 WebSocket Hub 踢线）
		if len(kickUsers) > 0 {
			hooks.Default.EmitSessionRevoked(hooks.SessionRevokedEvent{UserIDs: kickUsers})
		}
	}
}
