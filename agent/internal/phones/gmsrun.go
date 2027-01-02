package phones

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func managed(p store.Phone) bool {
	return p.Gapps && (p.AndroidVersion == 15 || p.AndroidVersion == 16)
}

// virtualPower 安卓 15/16（带不带商店都一样）用管家自己的电池服务（q1-health）：
// 不用的话无商店版读到板子内核的测试电池（固定 50%、3300mV），和系统广播的电量对不上（功能体检 2027-01-02）。
func virtualPower(p store.Phone) bool {
	return p.AndroidVersion == 15 || p.AndroidVersion == 16
}

type GMSInit struct {
	readyPair string
	Changes   int    `json:"startupChanges,omitempty"`
	Boot      string `json:"boot"`
	State     string `json:"state"`
	Detail    string `json:"detail"`
	Attempts  int    `json:"attempts"`
	Elapsed   int64  `json:"elapsedMs"`
	Legacy    string `json:"optionalHistory"`
}
type gmsRun struct {
	health          *StoreHealth
	recheck         chan struct{}
	verify          chan struct{}
	hardware        *HardwareCheck
	mu, sample      sync.Mutex
	id, proxy, boot string
	revision        uint64
	since           time.Time
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	wake            chan struct{}
	net             NetStatus
	init            GMSInit
}

func (s *Service) currentGMS(id string) *gmsRun {
	if v := s.gmsRuns.get(id); v != nil {
		return *v
	}
	return nil
}
func (r *gmsRun) view() (NetStatus, GMSInit) { r.mu.Lock(); defer r.mu.Unlock(); return r.net, r.init }
func (r *gmsRun) matches(proxy string, rev uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ctx.Err() == nil && r.proxy == proxy && r.revision == rev
}
func (r *gmsRun) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
func (r *gmsRun) reset(proxy string) {
	r.mu.Lock()
	r.proxy = proxy
	r.revision++
	r.since = time.Now()
	r.net = NetStatus{Boot: r.boot, Revision: r.revision, At: r.since.UTC(), State: "checking", Error: "等待网络确认"}
	r.mu.Unlock()
}
func (s *Service) proxyChanged(id string) {
	st := s.store.Snapshot()
	p, e := st.Phone(id)
	if e != nil || !managed(*p) {
		return
	}
	if r := s.currentGMS(id); r != nil {
		r.reset(p.ProxyID)
		r.signal()
	}
	s.resetNetCounts(id)
}
func (s *Service) resetNetCounts(id string) {
	s.nf.mu.Lock()
	defer s.nf.mu.Unlock()
	delete(s.nf.fails, id)
	delete(s.nf.oks, id)
	delete(s.nf.confirm, id)
}
func (s *Service) endGMS(id string) error {
	r := s.currentGMS(id)
	if r == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.done:
		s.gmsRuns.drop(id)
		s.netStat.drop(id)
		s.resetNetCounts(id)
		return nil
	case <-time.After(10 * time.Second):
		return fmt.Errorf("等待上轮设备任务退出超时，请重试")
	}
}
func (s *Service) beginGMS(p store.Phone, apply bool) {
	s.startGMS(p, apply, false)
}

func (s *Service) startGMS(p store.Phone, apply, fresh bool) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &gmsRun{verify: make(chan struct{}, 1), recheck: make(chan struct{}, 1), id: p.ID, ctx: ctx, cancel: cancel, boot: fmt.Sprintf("%x", time.Now().UnixNano()), done: make(chan struct{}), wake: make(chan struct{}, 1)}
	r.init = GMSInit{Boot: r.boot, State: "pending", Legacy: "skipped", Detail: "等待系统设置"}
	r.reset(p.ProxyID)
	if !s.gmsRuns.putIf(p.ID, r, func(old *gmsRun) bool { return true }) {
		cancel()
		return
	}
	go func() {
		defer close(r.done)
		if apply {
			s.configureSettings(ctx, p.ID, fresh)
		}
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		r.since = time.Now()
		r.mu.Unlock()
		done := make(chan struct{})
		go func() { defer close(done); s.checkGMS(r) }()
		auditDone := make(chan struct{})
		go func() { defer close(auditDone); s.monitorStore(r, p) }()
		s.watchGMS(r, apply)
		<-auditDone
		<-done
	}()
}
func waitGMS(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
func (s *Service) checkGMS(r *gmsRun) {
	var stable stableServices
	start := time.Now()
	for r.ctx.Err() == nil {
		s.waitStoreReady(r, &stable)
		if r.ctx.Err() != nil {
			return
		}
		// Initialization is a milestone. Package upgrades can replace either
		// process later, without an am_proc_died event.
		select {
		case r.recheck <- struct{}{}:
		default:
		}
		for {
			delay := time.Minute
			if time.Since(start) < 5*time.Minute {
				delay = 12 * time.Second
			}
			timer := time.NewTimer(delay)
			select {
			case <-r.ctx.Done():
				timer.Stop()
				return
			case <-r.verify:
				timer.Stop()
			case <-timer.C:
			}
			ctx, cancel := context.WithTimeout(r.ctx, 8*time.Second)
			out, err := s.run.Run(ctx, "docker", "exec", containerName(r.id), "sh", "-c", storeReadyProbe)
			cancel()
			if r.ctx.Err() != nil {
				return
			}
			if err == nil && stable.samples >= 3 && strings.TrimSpace(out) == stable.last {
				continue
			}
			stable.samples = 0
			r.mu.Lock()
			r.init.State = "waiting"
			r.init.Detail = "正在复核 Google 服务与桌面"
			r.mu.Unlock()
			select {
			case r.recheck <- struct{}{}:
			default:
			}
			break
		}
	}
}

func (s *Service) waitStoreReady(r *gmsRun, stable *stableServices) {
	ctx, cancel := context.WithTimeout(r.ctx, 120*time.Second)
	defer cancel()
	started := time.Now()
	for i := 1; ; i++ {
		state, detail := "complete", "商店和 Google 服务就绪"
		for _, pkg := range []string{"com.google.android.gms", "com.android.vending"} {
			out, err := s.run.Run(ctx, "docker", "exec", containerName(r.id), "pm", "path", pkg)
			if err != nil || !strings.Contains(out, "package:") {
				state, detail = "waiting", "等待软件包 "+pkg
				break
			}
		}
		if state == "complete" {
			out, err := s.run.Run(ctx, "docker", "exec", containerName(r.id), "sh", "-c", storeReadyProbe)
			if err != nil {
				out = ""
			}
			if ok, msg := stable.observe(out); !ok {
				state, detail = "waiting", msg
			}
		} else {
			stable.observe("")
		}
		if r.ctx.Err() != nil {
			state, detail = "cancelled", "设备已停止或待机"
		} else if ctx.Err() != nil {
			stable.samples = 0
			state, detail = "timeout", detail+" 超时"
		}
		r.mu.Lock()
		r.init.readyPair = ""
		if state == "complete" {
			r.init.readyPair = stable.last
		}
		r.init.State = state
		r.init.Changes = stable.changes
		r.init.Detail = detail
		r.init.Elapsed = time.Since(started).Milliseconds()
		r.init.Attempts = i
		r.mu.Unlock()
		if state != "waiting" {
			log.Printf("GMS readiness %s run=%s state=%s attempts=%d elapsed=%s", r.id, r.boot, state, i, time.Since(started).Round(time.Millisecond))
			return
		}
		waitGMS(ctx, 2*time.Second)
	}
}

// Validate the live pair before a managed app launch. Only a mismatch needs a
// fresh three-sample window. The background worker owns that window.
func (s *Service) verifyStoreLaunch(ctx context.Context, id string) error {
	snap := s.store.Snapshot()
	p, err := snap.Phone(id)
	if err != nil {
		return err
	}
	if !managed(*p) {
		return nil
	}
	r := s.currentGMS(id)
	if r == nil {
		return ErrNotReady
	}
	c, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	for c.Err() == nil && r.ctx.Err() == nil {
		_, i := r.view()
		if i.State == "timeout" {
			return fmt.Errorf("%w：Google 服务或桌面未恢复", ErrNotReady)
		}
		if i.State == "complete" {
			probe, stop := context.WithTimeout(c, 8*time.Second)
			out, e := s.run.Run(probe, "docker", "exec", containerName(id), "sh", "-c", storeReadyProbe)
			stop()
			_, now := r.view()
			if e == nil && i.matchesLive(out) && now.matchesLive(out) && r.ctx.Err() == nil && c.Err() == nil && s.currentGMS(id) == r {
				return nil
			}
			select {
			case r.verify <- struct{}{}:
			default:
			}
		}
		select {
		case <-r.ctx.Done():
			return ErrNotReady
		case <-c.Done():
			return fmt.Errorf("%w：等待 Google 服务或桌面稳定超时", ErrNotReady)
		case <-time.After(time.Second):
		}
	}
	return ErrNotReady
}

func (i GMSInit) matchesLive(raw string) bool {
	return i.State == "complete" && readyPair.MatchString(i.readyPair) && i.readyPair == strings.TrimSpace(raw)
}
