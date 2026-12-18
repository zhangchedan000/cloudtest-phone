package phones

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 断网自动待机（2026-12-07 用户要求：「网络有问题了，直接给它冻结，我这边换个网络就能拉起来」）。
//
// 每 15 秒经网络模块（mihomo）测一次每台手机当前代理节点通不通（只测节点，不进手机，很轻）：
//   - 跑着的手机，节点连续 3 轮不通（约 45 秒）→ 自动「待机」（就是管理页的待机：docker pause，秒恢复，
//     登录 / App / 开机时长都保留），并标上 NetFrozen，管理页显示「断网待机」；
//   - 被这样冻住的手机，每轮接着测它**当前**的代理：节点恢复了，或者用户在管理页给它换了一个能用的代理，
//     连续 2 轮通 → 自动恢复。内存紧张时它可能被「自动下沉」转成休眠（停容器），那就自动开机拉起来；
//   - 用户自己点开机 / 关机 / 恢复 / 休眠，就清掉 NetFrozen，以后不替用户做主（关机的不会被自动拉起来）。
//
// 只在「确定是节点坏了」时才冻：mihomo 自己连不上、配置里还没这个节点（刚换代理、还没同步）都不算，不动手机。
// 一轮里同一个代理只测一次（几台手机共用一个节点时不重复测）。
// 设置页可以关（state.NetFreeze，nil = 默认开）；关掉时把被冻住的都恢复。

const (
	netFreezeEvery = 15 * time.Second
	netFreezeFails = 3 // 连续几轮不通才冻
	netThawOKs     = 2 // 冻住后连续几轮通才恢复
)

// NodeProbe 测一个代理节点：ok = 通；sure = 结果可信（mihomo 没在跑、节点还没进配置时 sure=false，不据此冻手机）。
type NodeProbe func(ctx context.Context, proxyID string) (ok, sure bool)

// netFreezeOps 冻结用到的手机操作；测试时换掉（真实实现见 ops()）。
type netFreezeOps struct {
	state   func(ctx context.Context, id string) string
	suspend func(ctx context.Context, id string) error
	resume  func(ctx context.Context, id string) error
	start   func(ctx context.Context, id string) error
}

type netFreezer struct {
	confirm map[string]int
	mu      sync.Mutex
	probe   NodeProbe
	ops     *netFreezeOps
	fails   map[string]int
	oks     map[string]int
}

// SetNodeProbe 接上节点检测（main 里用网络模块的 NodeDelay）。没接就不做断网自动待机。
func (s *Service) SetNodeProbe(fn NodeProbe) {
	s.nf.mu.Lock()
	s.nf.probe = fn
	s.nf.mu.Unlock()
}

func (s *Service) freezeOps() netFreezeOps {
	s.nf.mu.Lock()
	o := s.nf.ops
	s.nf.mu.Unlock()
	if o != nil {
		return *o
	}
	return netFreezeOps{state: s.State, suspend: s.Suspend, resume: s.Resume, start: s.Start}
}

// NetFreezeEnabled 断网自动待机开没开（nil = 默认开）。
func (s *Service) NetFreezeEnabled() bool {
	st := s.store.Snapshot()
	return st.NetFreeze == nil || *st.NetFreeze
}

// SetNetFreeze 开 / 关断网自动待机（存进 state.json）。关掉时把被它冻住的手机都恢复（能恢复的）。
func (s *Service) SetNetFreeze(ctx context.Context, on bool) error {
	if err := s.store.Update(func(st *store.State) error {
		v := on
		st.NetFreeze = &v
		return nil
	}); err != nil {
		return err
	}
	s.nf.mu.Lock()
	clear(s.nf.fails)
	clear(s.nf.oks)
	clear(s.nf.confirm)
	s.nf.mu.Unlock()
	if on {
		return nil
	}
	ops := s.freezeOps()
	for _, p := range s.store.Snapshot().Phones {
		if !p.NetFrozen {
			continue
		}
		if ops.state(ctx, p.ID) == "suspended" {
			if err := ops.resume(ctx, p.ID); err != nil {
				log.Printf("关掉断网自动待机：恢复 %s 失败：%v", p.Name, err)
			}
		}
		s.setNetFrozen(p.ID, false)
	}
	return nil
}

// errNoChange 让 store.Update 放弃这次写盘（没变化）。
var errNoChange = errors.New("没变化")

// setNetFrozen 改一台的 NetFrozen 标记（没变就不写盘）。
func (s *Service) setNetFrozen(id string, v bool) {
	_ = s.store.Update(func(st *store.State) error {
		for i := range st.Phones {
			if st.Phones[i].ID == id {
				if st.Phones[i].NetFrozen == v {
					return errNoChange
				}
				st.Phones[i].NetFrozen = v
				return nil
			}
		}
		return errNoChange
	})
}

// clearNetFrozen 用户自己开机 / 关机 / 恢复 / 休眠时调：以后这台不再由断网自动待机替用户做主。
func (s *Service) clearNetFrozen(id string) {
	st := s.store.Snapshot()
	if p, err := st.Phone(id); err == nil && p.NetFrozen {
		s.setNetFrozen(id, false)
	}
	s.nf.mu.Lock()
	delete(s.nf.fails, id)
	delete(s.nf.oks, id)
	delete(s.nf.confirm, id)
	s.nf.mu.Unlock()
}

// RunNetFreeze 一直跑断网自动待机，直到 ctx 结束。
func (s *Service) RunNetFreeze(ctx context.Context) {
	for {
		s.netFreezeRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(netFreezeEvery):
		}
	}
}

// netFreezeRound 检查一轮。
func (s *Service) netFreezeRound(ctx context.Context) {
	s.nf.mu.Lock()
	probe := s.nf.probe
	if s.nf.fails == nil {
		s.nf.fails, s.nf.oks = map[string]int{}, map[string]int{}
	}
	s.nf.mu.Unlock()
	if probe == nil || !s.NetFreezeEnabled() {
		return
	}
	ops := s.freezeOps()

	// 同一轮里一个代理只测一次
	type result struct{ ok, sure bool }
	tested := map[string]result{}
	test := func(proxyID string) result {
		if r, ok := tested[proxyID]; ok {
			return r
		}
		c, cancel := context.WithTimeout(ctx, 12*time.Second)
		ok, sure := probe(c, proxyID)
		cancel()
		r := result{ok, sure}
		tested[proxyID] = r
		return r
	}
	count := func(m map[string]int, id string, add bool) int {
		s.nf.mu.Lock()
		defer s.nf.mu.Unlock()
		if add {
			m[id]++
		} else {
			delete(m, id)
		}
		return m[id]
	}

	for _, p := range s.store.Snapshot().Phones {
		if ctx.Err() != nil {
			return
		}
		state := ops.state(ctx, p.ID)
		if managed(p) {
			if (state == "running" && !p.NetFrozen) || p.NetFrozen && (state == "suspended" || state == "stopped" && p.StandbyMode == "cold") {
				r := s.currentGMS(p.ID)
				var rev uint64
				if r != nil {
					n, _ := r.view()
					rev = n.Revision
				}
				ok, sure := true, true
				if p.ProxyID != "" && p.ProxyID != DirectDevProxyID {
					t := test(p.ProxyID)
					ok, sure = t.ok, t.sure
				}
				s.gmsDecision(ctx, p, state, r, rev, ok, sure)
			} else {
				s.resetNetCounts(p.ID)
			}
			continue
		}
		direct := p.ProxyID == "" || p.ProxyID == DirectDevProxyID
		switch {
		case !p.NetFrozen && state == "running":
			count(s.nf.oks, p.ID, false)
			if direct {
				count(s.nf.fails, p.ID, false)
				continue
			}
			r := test(p.ProxyID)
			if !r.sure {
				continue
			}
			if r.ok {
				count(s.nf.fails, p.ID, false)
				continue
			}
			n := count(s.nf.fails, p.ID, true)
			log.Printf("断网自动待机：%s 的代理节点不通（%d/%d）", p.Name, n, netFreezeFails)
			if n < netFreezeFails {
				continue
			}
			count(s.nf.fails, p.ID, false)
			if err := ops.suspend(ctx, p.ID); err != nil {
				log.Printf("断网自动待机：%s 待机失败：%v", p.Name, err)
				continue
			}
			s.setNetFrozen(p.ID, true)
			log.Printf("断网自动待机：%s 已待机。节点恢复或换一个能用的代理，会自动恢复", p.Name)

		case p.NetFrozen && (state == "suspended" || (state == "stopped" && p.StandbyMode == "cold")):
			count(s.nf.fails, p.ID, false)
			if !direct {
				if r := test(p.ProxyID); !r.ok || !r.sure {
					count(s.nf.oks, p.ID, false)
					continue
				}
			}
			if n := count(s.nf.oks, p.ID, true); n < netThawOKs {
				continue
			}
			count(s.nf.oks, p.ID, false)
			var err error
			if state == "suspended" {
				err = ops.resume(ctx, p.ID)
			} else {
				err = ops.start(ctx, p.ID) // 冻着时内存紧张被自动下沉成休眠了：开机拉起来
			}
			if err != nil {
				log.Printf("断网自动待机：%s 网通了但恢复失败（下一轮再试）：%v", p.Name, err)
				continue
			}
			s.setNetFrozen(p.ID, false) // 真实的恢复 / 开机已经清过；测试替身不清，这里兜底
			log.Printf("断网自动待机：%s 的网通了，已自动恢复", p.Name)

		case p.NetFrozen && state == "starting":
			// 正在拉起来（或用户在开机），等它开完
		case p.NetFrozen:
			// 跑起来了 / 被关机了，但不是经过这里 —— 用户自己处理过了，标记作废
			s.setNetFrozen(p.ID, false)
			count(s.nf.oks, p.ID, false)
		default:
			count(s.nf.fails, p.ID, false)
			count(s.nf.oks, p.ID, false)
		}
	}
}
