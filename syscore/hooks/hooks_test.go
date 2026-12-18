package hooks

import (
	"context"
	"errors"
	"testing"
)

func TestBusMulticastAndUnsubscribe(t *testing.T) {
	bus := NewBus()
	var got []string
	unsub1 := bus.OnSessionRevoked(func(ev SessionRevokedEvent) {
		got = append(got, "a:"+ev.UserIDs[0])
	})
	bus.OnSessionRevoked(func(ev SessionRevokedEvent) {
		got = append(got, "b:"+ev.UserIDs[0])
	})

	bus.EmitSessionRevoked(SessionRevokedEvent{UserIDs: []string{"u1"}})
	if len(got) != 2 || got[0] != "a:u1" || got[1] != "b:u1" {
		t.Fatalf("期望多播收到 [a:u1 b:u1]，实际 %v", got)
	}

	unsub1()
	got = nil
	bus.EmitSessionRevoked(SessionRevokedEvent{UserIDs: []string{"u2"}})
	if len(got) != 1 || got[0] != "b:u2" {
		t.Fatalf("取消订阅后期望 [b:u2]，实际 %v", got)
	}
}

func TestBusBeforeLoginShortCircuitAndPanicIsolation(t *testing.T) {
	bus := NewBus()
	wantErr := errors.New("blocked")
	calledSecond := false
	bus.OnBeforeAdminLogin(func(context.Context, AuthEvent) error {
		return wantErr
	})
	bus.OnBeforeAdminLogin(func(context.Context, AuthEvent) error {
		calledSecond = true
		return nil
	})
	if err := bus.EmitBeforeAdminLogin(context.Background(), AuthEvent{UserID: "admin"}); !errors.Is(err, wantErr) {
		t.Fatalf("期望返回 %v，实际 %v", wantErr, err)
	}
	if calledSecond {
		t.Fatal("前置钩子返回错误后应短路，不应继续执行后续钩子")
	}

	afterCalled := false
	bus.OnAfterAdminLogin(func(context.Context, AuthEvent) {
		panic("boom")
	})
	bus.OnAfterAdminLogin(func(context.Context, AuthEvent) {
		afterCalled = true
	})
	bus.EmitAfterAdminLogin(context.Background(), AuthEvent{UserID: "admin"})
	if !afterCalled {
		t.Fatal("单个后置监听器 panic 不应阻断后续监听器")
	}
}
