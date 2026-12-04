package phones

import "sync"

// phoneLocks 每台手机一把锁：开机、关机、删除、重置对同一台串行执行。
// 否则开机走到一半被删除（容器又被建出来、成了没人管的孤儿），或开机和关机互相打架。
// 不同手机之间互不影响。
type phoneLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (p *phoneLocks) get(id string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.locks == nil {
		p.locks = map[string]*sync.Mutex{}
	}
	m := p.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		p.locks[id] = m
	}
	return m
}

// lock 等到拿到这台的锁；返回解锁函数。
func (p *phoneLocks) lock(id string) func() {
	m := p.get(id)
	m.Lock()
	return m.Unlock
}

// tryLock 拿不到（这台正在开机/关机/删除）就立刻返回 false。
func (p *phoneLocks) tryLock(id string) (func(), bool) {
	m := p.get(id)
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
}
