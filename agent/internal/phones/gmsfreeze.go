package phones

import (
	"context"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"log"
	"os"
)

// A missing, stale or contradictory observation breaks the failure streak.
func nextEvidence(fail, confirm int, ok, sure bool, n NetStatus) (int, int, bool) {
	if !sure || ok {
		return 0, 0, false
	}
	fail++
	if fail < 2 {
		return fail, 0, false
	}
	if n.HTTPS || !n.DualFailure || n.State != "limited" {
		return 0, 0, false
	}
	confirm++
	return fail, confirm, fail >= netFreezeFails && confirm >= 2
}

func (s *Service) gmsDecision(ctx context.Context, p store.Phone, state string, r *gmsRun, rev uint64, ok, sure bool) {
	id := p.ID
	if !sure {
		s.resetNetCounts(id)
		return
	}
	if p.NetFrozen {
		if !ok {
			s.resetNetCounts(id)
			return
		}
		s.nf.mu.Lock()
		if s.nf.oks == nil {
			s.nf.oks = map[string]int{}
		}
		s.nf.oks[id]++
		success := s.nf.oks[id]
		s.nf.mu.Unlock()
		if success < netThawOKs {
			return
		}
	} else {
		if ok || r == nil || !r.matches(p.ProxyID, rev) {
			s.resetNetCounts(id)
			return
		}
		s.nf.mu.Lock()
		fail, confirm := s.nf.fails[id], s.nf.confirm[id]
		s.nf.mu.Unlock()
		var n NetStatus
		if fail >= 1 {
			n = s.sampleGMS(r)
		}
		if !r.matches(p.ProxyID, rev) {
			return
		}
		fail, confirm, pause := nextEvidence(fail, confirm, ok, sure, n)
		s.nf.mu.Lock()
		if s.nf.confirm == nil {
			s.nf.confirm = map[string]int{}
		}
		if s.nf.fails == nil {
			s.nf.fails = map[string]int{}
		}
		s.nf.fails[id] = fail
		s.nf.confirm[id] = confirm
		s.nf.mu.Unlock()
		log.Printf("GMS network %s run=%s revision=%d node=failed validated=%t https=%t dual=%t streak=%d confirmed=%d", id, r.boot, rev, n.Validated, n.HTTPS, n.DualFailure, fail, confirm)
		if !pause {
			return
		}
		if os.Getenv("PP_GMS_OBSERVE") == "1" {
			s.resetNetCounts(id)
			return
		}
	}
	defer s.plocks.lock(id)()
	s.resetNetCounts(id)
	st := s.store.Snapshot()
	cur, e := st.Phone(id)
	if e != nil || ctx.Err() != nil || !s.NetFreezeEnabled() || cur.NetFrozen != p.NetFrozen || cur.ProxyID != p.ProxyID || !managed(*cur) || s.State(ctx, id) != state {
		return
	}
	if !p.NetFrozen {
		if r != s.currentGMS(id) || !r.matches(p.ProxyID, rev) {
			return
		}
		latest, _ := r.view()
		if !latest.DualFailure || latest.HTTPS {
			return
		}
		if err := s.suspendLocked(ctx, id); err != nil {
			log.Printf("GMS network %s pause failed: %v", id, err)
			return
		}
		s.setNetFrozen(id, true)
		log.Printf("断网自动待机：%s 节点与手机内双目标均失败，已待机", id)
		return
	}
	var err error
	if state == "suspended" {
		err = s.resumeLocked(ctx, id)
	} else if state == "stopped" && cur.StandbyMode == "cold" {
		err = s.startLocked(ctx, id)
	} else {
		return
	}
	if err != nil {
		log.Printf("GMS network %s resume pending: %v", id, err)
		return
	}
	s.setNetFrozen(id, false)
	log.Printf("断网自动待机：%s 已恢复，重新验证网络", id)
}
