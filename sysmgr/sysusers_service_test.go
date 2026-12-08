// 文件职责：测试用户服务经 SysExtension.UsersBlocked 通知业务扩展模块的鸭子类型匹配与空切片短路行为。
package sysmgr

import (
	"slices"
	"testing"

	"github.com/pony5551/PnWind/core"
)

type stubUsersBlockedExt struct {
	calls [][]string
}

func (s *stubUsersBlockedExt) UsersBlocked(userIDs []string) {
	s.calls = append(s.calls, slices.Clone(userIDs))
}

type stubUnrelatedExt struct{}

// TestUsersBlockedExtensionDispatch 验证 usersBlocked 仅通知实现 UsersBlocked([]string) 的扩展对象，
// 忽略未实现该接口的扩展，且空切片直接短路不触发调用。
func TestUsersBlockedExtensionDispatch(t *testing.T) {
	ext1 := &stubUsersBlockedExt{}
	ext2 := &stubUsersBlockedExt{}
	const (
		k1 = "_test_users_blocked_ext_1"
		k2 = "_test_users_blocked_ext_2"
		k3 = "_test_users_blocked_unrelated"
	)
	core.GConfig.SysExtension.Store(k1, ext1)
	core.GConfig.SysExtension.Store(k2, ext2)
	core.GConfig.SysExtension.Store(k3, stubUnrelatedExt{})
	t.Cleanup(func() {
		core.GConfig.SysExtension.Delete(k1)
		core.GConfig.SysExtension.Delete(k2)
		core.GConfig.SysExtension.Delete(k3)
	})

	// 空切片 / nil 短路，不应触发任何回调
	usersBlocked(nil)
	usersBlocked([]string{})
	if len(ext1.calls) != 0 || len(ext2.calls) != 0 {
		t.Fatalf("空 userIDs 不应触发 UsersBlocked 回调: ext1=%v ext2=%v", ext1.calls, ext2.calls)
	}

	// 非空切片应同时通知两个已实现的扩展模块
	want := []string{"u1001", "u1002"}
	usersBlocked(want)
	for i, ext := range []*stubUsersBlockedExt{ext1, ext2} {
		if len(ext.calls) != 1 || !slices.Equal(ext.calls[0], want) {
			t.Fatalf("扩展 %d 收到的 userIDs 不符: got=%v, want=%v", i+1, ext.calls, want)
		}
	}
}
