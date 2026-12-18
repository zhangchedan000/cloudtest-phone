package phones

import (
	"context"
	"strings"
	"sync"
	"time"
)

// 上网健康检查（2026-11-15 断网事故后加，踩坑 #34）：
// 后台定期从每台运行中的手机里连一次外网，结果在管理页显示，连不上就标红。
// 以前只测功能不测外网，断了一个小时才被用户发现。
//
// 做法：在容器里用 nc 发一个 HTTP 请求到谷歌的连通性检测地址（安卓自己检测网络也用它），返回 204 = 能上网。
// 这个请求和手机里其他流量一样经网络模块、走这台手机自己的代理，所以也能发现「这台的代理挂了」。

// NetStatus 一台手机最近一次上网检查的结果。
type NetStatus struct {
	State       string    `json:"state,omitempty"`
	Boot        string    `json:"boot,omitempty"`
	Revision    uint64    `json:"revision,omitempty"`
	Validated   bool      `json:"validated"`
	HTTPS       bool      `json:"https"`
	DualFailure bool      `json:"dualFailure,omitempty"`
	OK          bool      `json:"ok"`
	Error       string    `json:"error,omitempty"`
	At          time.Time `json:"at"`
}

// netProbe 发完请求后让输入再保持 10 秒：toybox nc 读到输入结束就断开，不等回应（-q 参数在这个版本里不起作用，
// 实测 50 毫秒就退出）。直连时回应来得快碰巧能收到，走高延迟代理（香港节点约 1 秒）就一直是空的，
// 被误报成「上不了外网」（踩坑 #51）。代价是每次检查固定约 10 秒，后台最多 4 台并发，没关系。
const netProbe = `(printf 'GET /generate_204 HTTP/1.1\r\nHost: connectivitycheck.gstatic.com\r\nConnection: close\r\n\r\n'; sleep 10) | nc -w 10 connectivitycheck.gstatic.com 80 2>&1 | head -1`

// netDNSProbe 手机里能不能查到域名：ping 先解析域名，查不到时输出 unknown host（不管 ping 通不通，网络模块本来就不放行 ICMP）。
const netDNSProbe = `ping -c 1 -W 2 connectivitycheck.gstatic.com 2>&1 | head -2`

// netRecheckEvery 同一个代理因为「手机上不了网」触发重测，最少隔多久一次（检查每 2 分钟一轮，别每轮都测）。
const netRecheckEvery = 10 * time.Minute

// CheckInternet 从这台手机里试连外网。设备没在运行返回 nil。
// 连不上时找出是哪一段坏了（2026-12-06 用户要求「以后不能再出现说不清的断网」，踩坑 #217）：
// 先重测这台的代理（节点不通 → 让用户换代理），代理是好的再看手机能不能查到域名（DNS 不通 → 网络模块的问题）。
func (s *Service) CheckInternet(ctx context.Context, id string) *NetStatus {
	if s.State(ctx, id) != "running" {
		return nil
	}
	out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", netProbe)
	line := strings.TrimSpace(out)
	st := NetStatus{At: s.now().UTC()}
	if err == nil && strings.Contains(line, " 204") {
		st.OK = true
		return &st
	}
	if reason := s.diagnoseNet(ctx, id); reason != "" {
		st.Error = reason
		return &st
	}
	switch {
	case line == "" || strings.Contains(line, "Timeout"):
		st.Error = "连不上外网（超时）：检查这台的代理，或者网络模块（mihomo、策略路由）"
	default:
		st.Error = "连不上外网：" + line
	}
	return &st
}

// diagnoseNet 手机上不了网时找原因；找不出返回空。
func (s *Service) diagnoseNet(ctx context.Context, id string) string {
	snap := s.store.Snapshot()
	ph, err := snap.Phone(id)
	if err != nil || ph == nil {
		return ""
	}
	if pid := ph.ProxyID; pid != "" && pid != DirectDevProxyID {
		if s.proxyChecker != nil && s.netRecheckDue(pid) {
			cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			_ = s.proxyChecker(cctx, pid)
			cancel()
			snap = s.store.Snapshot()
		}
		if px := snap.Proxy(pid); px != nil && px.Check != nil && !px.Check.OK {
			why := px.Check.Error
			if why == "" {
				why = "检测不通"
			}
			return "这台的代理「" + px.Name + "」连不上（" + why + "）：在手机窗口换一个能用的代理，或者检查这个节点的服务器"
		}
	}
	out, _ := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", netDNSProbe)
	if strings.Contains(strings.ToLower(out), "unknown host") {
		return "代理是通的，但手机查不到域名（DNS）：网络模块的 DNS 出了问题，所有手机都会受影响。重启管家试试，不行把这条发给开发看"
	}
	return ""
}

// netRecheckDue 这个代理现在可以因为断网重测吗（限频）。
func (s *Service) netRecheckDue(proxyID string) bool {
	s.netRecheckMu.Lock()
	defer s.netRecheckMu.Unlock()
	if s.netRecheckAt == nil {
		s.netRecheckAt = map[string]time.Time{}
	}
	now := s.now()
	if last, ok := s.netRecheckAt[proxyID]; ok && now.Sub(last) < netRecheckEvery {
		return false
	}
	s.netRecheckAt[proxyID] = now
	return true
}

// SampleInternet 检查一轮所有运行中的手机（最多同时 4 台）。
func (s *Service) SampleInternet(ctx context.Context) {
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, p := range s.store.Snapshot().Phones {
		if managed(p) {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if st := s.CheckInternet(c, id); st != nil {
				s.netStat.put(id, *st)
			} else {
				s.netStat.drop(id)
			}
		}(p.ID)
	}
	wg.Wait()
}

// RunInternetChecker 一直检查，直到 ctx 结束。
func (s *Service) RunInternetChecker(ctx context.Context, every time.Duration) {
	for {
		s.EnsureWifi(ctx)
		s.SampleInternet(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
