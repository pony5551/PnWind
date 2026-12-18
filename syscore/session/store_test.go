package session

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/syscore/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type stubTouchDB struct {
	execCalls atomic.Int32
	lastTids  []string
}

func (d *stubTouchDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	d.execCalls.Add(1)
	if len(args) >= 1 {
		if tids, ok := args[0].([]string); ok {
			d.lastTids = append([]string(nil), tids...)
		}
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (d *stubTouchDB) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, pgx.ErrNoRows
}

func (d *stubTouchDB) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return nil }

func TestPrincipalPermMapAndDeptAware(t *testing.T) {
	now := time.Now()
	p := NewPrincipal(models.SysTokenList{
		TokenId:     "tok-1",
		UserType:    models.UserTypeAdmin,
		UserId:      "admin01",
		Roles:       database.StringArray{"r_ops"},
		UserMenuSet: database.StringArray{"m_sysdept:list", "m_sysdept:add"},
		Ip:          "10.0.0.1",
		UpdatedAt:   now,
	}, 42, true)

	if !p.HasPerm("m_sysdept:list") || p.HasPerm("m_sysrole:del") {
		t.Fatal("PermMap O(1) 鉴权结果不符")
	}
	if did, ok := p.GetDeptID(); !ok || did != 42 {
		t.Fatalf("GetDeptID 期望 (42, true)，实际 (%d, %v)", did, ok)
	}
	if models.UserIdOf(p) != "" {
		t.Fatal("管理员 Principal 的 UserIdOf 应返回空串")
	}
	u := NewPrincipal(models.SysTokenList{UserType: models.UserTypeUser, UserId: "u100"}, 0, false)
	if models.UserIdOf(u) != "u100" {
		t.Fatalf("普通用户 Principal 的 UserIdOf 期望 u100，实际 %q", models.UserIdOf(u))
	}
}

func TestTouchCoalescingAndClusterRevoke(t *testing.T) {
	s := NewStore(128, time.Minute)
	db := &stubTouchDB{}

	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	p := NewPrincipal(models.SysTokenList{
		TokenId:   "tok-abc",
		UserType:  models.UserTypeAdmin,
		UserId:    "u1",
		Ip:        "1.1.1.1",
		UpdatedAt: base,
	}, 0, false)

	// 存入 L1 缓存（无需独立倒排索引）
	s.l1.Set("tok-abc", p, time.Minute)

	// 同 IP 10 秒内不触发刷盘
	s.RecordTouch(db, p, "1.1.1.1", base.Add(10*time.Second))
	s.FlushNow(context.Background())
	if db.execCalls.Load() != 0 {
		t.Fatalf("节流窗口内不应触发写库，实际 %d 次", db.execCalls.Load())
	}

	// IP 变化触发 1 次登记；连续再次同 IP 不重复入队
	s.RecordTouch(db, p, "2.2.2.2", base.Add(15*time.Second))
	s.RecordTouch(db, p, "2.2.2.2", base.Add(20*time.Second))
	s.FlushNow(context.Background())
	if db.execCalls.Load() != 1 || len(db.lastTids) != 1 || db.lastTids[0] != "tok-abc" {
		t.Fatalf("期望合并刷盘 1 次（tok-abc），实际 calls=%d tids=%v", db.execCalls.Load(), db.lastTids)
	}

	// 模拟集群事件按用户吊销，L1 应立即清除
	s.handleClusterEvent(clustersync.Event{Topic: clustersync.TopicSessionRevoke, Keys: []string{"u:u1"}})
	if _, ok := s.l1.Get("tok-abc"); ok {
		t.Fatal("按用户吊销后 L1 不应再命中 tok-abc")
	}
}

type mockLookupRows struct {
	done bool
	cols []any
}

func (r *mockLookupRows) Close()                        {}
func (r *mockLookupRows) Err() error                    { return nil }
func (r *mockLookupRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *mockLookupRows) FieldDescriptions() []pgconn.FieldDescription {
	names := []string{"id", "token_id", "user_type", "user_id", "roles", "menuset", "ip", "created_at", "updated_at", "dept_id", "has_dept"}
	fds := make([]pgconn.FieldDescription, len(names))
	for i, n := range names {
		fds[i] = pgconn.FieldDescription{Name: n}
	}
	return fds
}
func (r *mockLookupRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}
func (r *mockLookupRows) Scan(dest ...any) error {
	for i := range dest {
		switch d := dest[i].(type) {
		case *uint64:
			*d = r.cols[i].(uint64)
		case *int64:
			*d = r.cols[i].(int64)
		case *int16:
			*d = r.cols[i].(int16)
		case *string:
			*d = r.cols[i].(string)
		case *database.StringArray:
			*d = r.cols[i].(database.StringArray)
		case *time.Time:
			*d = r.cols[i].(time.Time)
		case *bool:
			*d = r.cols[i].(bool)
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}
func (r *mockLookupRows) Values() ([]any, error) { return r.cols, nil }
func (r *mockLookupRows) RawValues() [][]byte    { return nil }
func (r *mockLookupRows) Conn() *pgx.Conn        { return nil }
func (r *mockLookupRows) TypeMap() *pgtype.Map   { return pgtype.NewMap() }

type mockLookupDB struct {
	mu          sync.RWMutex
	tokens      map[string]models.SysTokenList
	afterSelect func(tokenID string)
}

func (d *mockLookupDB) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (d *mockLookupDB) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	tid, _ := args[0].(string)
	d.mu.RLock()
	tk, ok := d.tokens[tid]
	d.mu.RUnlock()
	if d.afterSelect != nil {
		d.afterSelect(tid)
	}
	if !ok {
		return &mockLookupRows{done: true}, nil
	}
	return &mockLookupRows{
		cols: []any{
			tk.Id, tk.TokenId, tk.UserType, tk.UserId,
			tk.Roles, tk.UserMenuSet, tk.Ip, tk.CreatedAt, tk.UpdatedAt,
			int64(7), true,
		},
	}, nil
}
func (d *mockLookupDB) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return nil }

// TestSessionLookupVsRevokeNoResurrection 验证冷回源读取到旧数据库快照期间若发生并发吊销，
// revokeGen 代际保护会阻止旧快照回填 L1 缓存，杜绝已吊销令牌在缓存中复活。
func TestSessionLookupVsRevokeNoResurrection(t *testing.T) {
	s := NewStore(128, time.Minute)
	inQuery := make(chan struct{})
	releaseQuery := make(chan struct{})
	now := time.Now()

	db := &mockLookupDB{
		tokens: map[string]models.SysTokenList{
			"tok-race": {
				Id: 1, TokenId: "tok-race", UserType: models.UserTypeAdmin, UserId: "u-race",
				Roles: database.StringArray{"r_ops"}, UserMenuSet: database.StringArray{"m_sysdept:list"},
				Ip: "127.0.0.1", CreatedAt: now, UpdatedAt: now,
			},
		},
		afterSelect: func(tid string) {
			if tid == "tok-race" {
				close(inQuery)
				<-releaseQuery
			}
		},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = s.Lookup(context.Background(), db, "tok-race")
	}()

	<-inQuery
	// 并发执行数据库删表 + 吊销令牌与用户会话（此时 L1 尚无该键）
	db.mu.Lock()
	delete(db.tokens, "tok-race")
	db.mu.Unlock()
	s.InvalidateTokens(context.Background(), "tok-race")
	s.InvalidateUsers(context.Background(), true, "u-race")
	close(releaseQuery)
	wg.Wait()

	// 确认旧快照未被写回 L1，再次查询应直接回源发现已删除并返回 ErrNoRows
	if _, cached := s.l1.Get("tok-race"); cached {
		t.Fatal("回源期间发生吊销后，旧快照不应写入 L1 缓存")
	}
	db.afterSelect = nil
	if p, err := s.Lookup(context.Background(), db, "tok-race"); err == nil || p != nil {
		t.Fatalf("已吊销令牌不应复活，实际 p=%v err=%v", p, err)
	}
}

// TestSessionBoundedCacheWithoutIndexLeak 验证大量短命会话经由 Lookup 加载并被容量驱逐后，
// Store 内部严格受 L1 maxEntries 约束，不再残留无界倒排索引。
func TestSessionBoundedCacheWithoutIndexLeak(t *testing.T) {
	s := NewStore(64, 10*time.Millisecond)
	now := time.Now()
	db := &mockLookupDB{tokens: make(map[string]models.SysTokenList, 600)}
	for i := 0; i < 600; i++ {
		tid := fmt.Sprintf("tok-%d", i)
		db.tokens[tid] = models.SysTokenList{
			Id: uint64(i + 1), TokenId: tid, UserType: models.UserTypeAdmin, UserId: fmt.Sprintf("user-%d", i),
			Roles: database.StringArray{"r_ops"}, UserMenuSet: database.StringArray{"m_sysdept:list"},
			Ip: "127.0.0.1", CreatedAt: now, UpdatedAt: now,
		}
	}
	ctx := context.Background()
	for i := 0; i < 600; i++ {
		if _, err := s.Lookup(ctx, db, fmt.Sprintf("tok-%d", i)); err != nil {
			t.Fatalf("Lookup %d 失败: %v", i, err)
		}
	}
	if n := s.l1.Len(); n > 64 {
		t.Fatalf("L1 条目数超过上限 64，实际 %d", n)
	}
}
