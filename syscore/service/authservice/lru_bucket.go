// 文件职责：限流守卫共用的泛型双侵入式双向链表有界容器 dualLRU[V]。
// 统一消除 admin_login_guard.go 与 login_guard.go 中重复的手写双链表指针维护逻辑。
//
// 并发约定：dualLRU 本身无锁，所有方法均须在调用方外层 sync.Mutex 保护下调用；
//   - regular 链表：普通活跃项（未锁定且无在途并发），满表时优先从头部 O(1) 淘汰最久未活跃项；
//   - protect 链表：处于锁定或在途并发保护态的项，防止随机账号/IP 洪泛将已锁定目标挤出。
package authservice

type dualNode[V any] struct {
	key       string
	val       V
	prev      *dualNode[V]
	next      *dualNode[V]
	inProtect bool // false=普通链表，true=锁定/在途保护链表
	linked    bool // 是否已挂入任一条链表
}

type dualLRU[V any] struct {
	m           map[string]*dualNode[V]
	regularHead *dualNode[V]
	regularTail *dualNode[V]
	protectHead *dualNode[V]
	protectTail *dualNode[V]
}

func (d *dualLRU[V]) len() int {
	return len(d.m)
}

func (d *dualLRU[V]) get(key string) (*dualNode[V], bool) {
	if d.m == nil {
		return nil, false
	}
	n, ok := d.m[key]
	return n, ok
}

// putNew 插入一个全新的键并返回对应节点（延迟初始化底层 map，兼容零值结构体）。
func (d *dualLRU[V]) putNew(key string, val V) *dualNode[V] {
	if d.m == nil {
		d.m = make(map[string]*dualNode[V])
	}
	n := &dualNode[V]{key: key, val: val}
	d.m[key] = n
	return n
}

// unlink 将节点从当前所在链表摘除（O(1)）。
func (d *dualLRU[V]) unlink(n *dualNode[V]) {
	if n == nil || !n.linked {
		return
	}
	var head, tail **dualNode[V]
	if n.inProtect {
		head, tail = &d.protectHead, &d.protectTail
	} else {
		head, tail = &d.regularHead, &d.regularTail
	}
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		*head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		*tail = n.prev
	}
	n.prev, n.next = nil, nil
	n.linked = false
}

// pushTail 将节点移至目标链表尾部（最新位置）；若已在任一链表中则先摘除（O(1)）。
func (d *dualLRU[V]) pushTail(n *dualNode[V], protect bool) {
	if n == nil {
		return
	}
	if n.linked {
		d.unlink(n)
	}
	var head, tail **dualNode[V]
	if protect {
		head, tail = &d.protectHead, &d.protectTail
	} else {
		head, tail = &d.regularHead, &d.regularTail
	}
	n.inProtect = protect
	n.prev = *tail
	n.next = nil
	if *tail != nil {
		(*tail).next = n
	} else {
		*head = n
	}
	*tail = n
	n.linked = true
}

// remove 从链表与哈希表中同步移除节点（O(1)）。
func (d *dualLRU[V]) remove(n *dualNode[V]) {
	if n == nil {
		return
	}
	d.unlink(n)
	delete(d.m, n.key)
}

// reapRegularHead 按固定小步长清理普通链表头部已过期条目（遇首个未过期项立即停止，保持 O(1)）。
func (d *dualLRU[V]) reapRegularHead(maxSteps int, expired func(*V) bool) {
	for steps := 0; steps < maxSteps && d.regularHead != nil; steps++ {
		if !expired(&d.regularHead.val) {
			break
		}
		d.remove(d.regularHead)
	}
}

// reapProtectHead 按固定小步长检查保护链表头部条目：
// handle 返回 true 表示已处理（删除或降级出 protectHead）可继续检查下一个，返回 false 表示仍在保护态立即停止。
func (d *dualLRU[V]) reapProtectHead(maxSteps int, handle func(*dualNode[V]) bool) {
	for steps := 0; steps < maxSteps && d.protectHead != nil; steps++ {
		if !handle(d.protectHead) {
			break
		}
	}
}

// evictOldest 在满表时淘汰 1 个条目：优先淘汰普通链表头部（最老且未保护）；
// 仅当普通链表为空时，从保护链表头部起查找首个满足 canEvictProtected 的条目淘汰。
func (d *dualLRU[V]) evictOldest(canEvictProtected func(*V) bool) bool {
	if d.regularHead != nil {
		d.remove(d.regularHead)
		return true
	}
	for cur := d.protectHead; cur != nil; cur = cur.next {
		if canEvictProtected == nil || canEvictProtected(&cur.val) {
			d.remove(cur)
			return true
		}
	}
	return false
}
