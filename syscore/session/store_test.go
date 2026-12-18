package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/syscore/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

	// 存入 L1 并建立用户倒排索引
	s.l1.Set("tok-abc", p, time.Minute)
	s.indexToken("u1", "tok-abc")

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
