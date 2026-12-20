package phones

import (
	"context"
	"log"
	"strings"
	"time"
)

// Retry only the first association of this boot. Never reconnect after a
// successful connection, a proxy change, resume, or a user turning Wi-Fi off.
type wifiRecovery struct {
	enabled  bool
	attempts int
	misses   int
	last     time.Duration
}

func (w *wifiRecovery) due(n NetStatus, elapsed time.Duration) bool {
	if n.OK || n.Revision != 1 || elapsed > 90*time.Second {
		w.enabled = false
	}
	if !w.enabled || w.attempts >= 2 || n.Error != "等待默认网络" {
		w.misses = 0
		return false
	}
	w.misses++
	if w.misses < 2 || elapsed-w.last < 12*time.Second {
		return false
	}
	w.last = elapsed
	w.attempts++
	w.misses = 0
	return true
}

func wifiDisconnected(status string) bool {
	lines := "\n" + strings.ReplaceAll(strings.TrimSpace(status), "\r", "") + "\n"
	return strings.Contains(lines, "\nWifi is enabled\n") && strings.Contains(lines, "\nWifi is not connected\n")
}

func (s *Service) retryInitialWifi(r *gmsRun, n NetStatus) {
	if !s.wifiActive(r.id) || s.currentGMS(r.id) != r {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 12*time.Second)
	defer cancel()
	st := s.store.Snapshot()
	p, err := st.Phone(r.id)
	if err != nil || !managed(*p) || !r.matches(p.ProxyID, n.Revision) {
		return
	}
	plan, err := s.wifiPlan(r.id, s.resolvedValues(*p, st))
	if err != nil {
		return
	}
	s.ensureWifi(ctx, r.id)
	name := containerName(r.id)
	status, err := s.run.Run(ctx, "docker", "exec", name, "cmd", "wifi", "status")
	if err != nil || !wifiDisconnected(status) || !r.matches(p.ProxyID, n.Revision) {
		return
	}
	_, err = s.run.Run(ctx, "docker", "exec", name, "cmd", "wifi", "connect-network", plan.SSID, "wpa2", plan.Passphrase)
	log.Printf("WiFi %s run=%s revision=%d associationRequested=%t", r.id, r.boot, n.Revision, err == nil)
}
