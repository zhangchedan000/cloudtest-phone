package phones

import (
	"context"
	"log"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 三态分层（踩坑 #178）：
//   在用(running) → 待机(suspended, docker pause，秒开、占内存+binder) → 休眠(stopped+StandbyMode=cold，
//   0 占用、存固态、约 45 秒冷开但开机时长/boot_id/电池造假成「一直在线」)。
// 防憋爆：开机/恢复前内存或 binder 不够，自动把「最久没用、没锁定」的待机台转休眠腾位置（makeRoom）；
// 腾不出就让后面的硬闸（reserveStart / checkMemoryBudget）干净拦住，绝不 OOM、绝不降级共用 binder（那会崩）。

// autoSinkEnabled 自动下沉开没开（state.AutoSink，nil = 默认开）。
func (s *Service) autoSinkEnabled() bool {
	st := s.store.Snapshot()
	return st.AutoSink == nil || *st.AutoSink
}

// AutoSinkEnabled 导出给 API。
func (s *Service) AutoSinkEnabled() bool { return s.autoSinkEnabled() }

// SetAutoSink 开/关自动下沉（存进 state.json）。
func (s *Service) SetAutoSink(on bool) error {
	return s.store.Update(func(st *store.State) error {
		v := on
		st.AutoSink = &v
		return nil
	})
}

// touchActive 记一下这台最近被用（开机/恢复）。自动下沉挑「最久没用」的就按它。
func (s *Service) touchActive(id string) {
	_ = s.store.Update(func(st *store.State) error {
		for i := range st.Phones {
			if st.Phones[i].ID == id {
				now := s.now().UTC()
				st.Phones[i].LastActiveAt = &now
				return nil
			}
		}
		return nil
	})
}

// hasFreeBinderSlot 还有没有空闲 binder 槽（给要开的 id 用）。
func (s *Service) hasFreeBinderSlot(ctx context.Context, st store.State, id string) bool {
	slot, _ := s.assignBinderSlot(ctx, st, id)
	return slot >= 0
}

// lruSuspended 挑一台「待机中、没锁定、不是 id 自己」最久没用的，用来下沉腾位置。没有返回 ""。
func (s *Service) lruSuspended(ctx context.Context, st store.State, exclude string) string {
	pick := ""
	var oldest time.Time
	for _, p := range st.Phones {
		if p.ID == exclude || p.Pinned {
			continue
		}
		if s.State(ctx, p.ID) != "suspended" {
			continue
		}
		t := p.CreatedAt
		if p.LastActiveAt != nil {
			t = *p.LastActiveAt
		}
		if pick == "" || t.Before(oldest) {
			pick, oldest = p.ID, t
		}
	}
	return pick
}

// makeRoom 开机/恢复前腾位置：自动下沉开着、且内存或 binder 不够时，把最久没用的待机台转休眠，直到够位或没得腾。
// needMem = 这台要占的内存上限(MB)；needSlot = 是否要一个 binder 槽（开机要，恢复不要——它已占着槽）。
func (s *Service) makeRoom(ctx context.Context, id string, needMem int64, needSlot bool) {
	if !s.autoSinkEnabled() {
		return
	}
	for i := 0; i < 128; i++ { // 上限防死循环
		st := s.store.Snapshot()
		slotOK := !needSlot || s.hasFreeBinderSlot(ctx, st, id)
		memOK := s.checkMemoryBudget(ctx, id, needMem, 0, nil) == nil
		if slotOK && memOK {
			return
		}
		victim := s.lruSuspended(ctx, st, id)
		if victim == "" {
			return // 没有可下沉的待机台了，让硬闸去拦（绝不硬开）
		}
		// 只试一下锁：那台正在被别的操作（开机/删除）占着就不动它，免得两台互相等着腾位置卡死
		unlock, ok := s.plocks.tryLock(victim)
		if !ok {
			log.Printf("内存/binder 紧张：待机台 %s 正在被别的操作占用，不下沉", victim)
			return
		}
		log.Printf("内存/binder 紧张：自动把待机台 %s 转休眠（下沉固态）腾位置给 %s", victim, id)
		_ = s.markStandby(victim, "cold") // 标成休眠池，UI 显示「休眠」
		err := s.stopLocked(ctx, victim)
		unlock()
		if err != nil {
			log.Printf("自动下沉 %s 失败：%v", victim, err)
			return // 停不掉就别死循环，让硬闸拦
		}
	}
}

// markStandby 设一台的待机池偏好（"warm"=待机 / "cold"=休眠）。
func (s *Service) markStandby(id, mode string) error {
	return s.store.Update(func(st *store.State) error {
		for i := range st.Phones {
			if st.Phones[i].ID == id {
				st.Phones[i].StandbyMode = mode
				return nil
			}
		}
		return nil
	})
}

// SetPinned 锁定/解锁一台（锁定的待机台自动下沉绝不碰）。
func (s *Service) SetPinned(id string, pinned bool) error {
	return s.store.Update(func(st *store.State) error {
		for i := range st.Phones {
			if st.Phones[i].ID == id {
				st.Phones[i].Pinned = pinned
				return nil
			}
		}
		return nil
	})
}
