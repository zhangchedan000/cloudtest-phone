package phones

import "sync"

// tracker 按设备记一份最新状态（并发安全）。
type tracker[T any] struct {
	mu     sync.Mutex
	status map[string]T
}

func (t *tracker[T]) put(id string, v T) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status == nil {
		t.status = map[string]T{}
	}
	t.status[id] = v
}

func (t *tracker[T]) drop(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.status, id)
}

func (t *tracker[T]) get(id string) *T {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v, ok := t.status[id]; ok {
		return &v
	}
	return nil
}

// putIf 在同一把锁里「检查 + 写入」：busy(当前值) 为真就不写、返回 false。
// 用来防两个请求同时通过「没在做」的检查（例如连点两下恢复）。
func (t *tracker[T]) putIf(id string, v T, busy func(cur T) bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.status[id]; ok && busy(cur) {
		return false
	}
	if t.status == nil {
		t.status = map[string]T{}
	}
	t.status[id] = v
	return true
}

// some 有没有任何一台的状态满足 f。
func (t *tracker[T]) some(f func(id string, v T) bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, v := range t.status {
		if f(id, v) {
			return true
		}
	}
	return false
}
