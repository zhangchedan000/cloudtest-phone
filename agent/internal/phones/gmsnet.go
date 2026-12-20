package phones

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

var activeDefault = regexp.MustCompile("Active default network: +([0-9]+)")

func activeValidated(out string) (bool, string) {
	m := activeDefault.FindStringSubmatch(out)
	if len(m) != 2 {
		return false, "等待默认网络"
	}
	for _, l := range strings.Split(out, "\n") {
		if !strings.Contains(l, "NetworkAgentInfo{network{"+m[1]+"}") {
			continue
		}
		if strings.Contains(l, "IS_VALIDATED") {
			return true, ""
		}
		return false, "等待 Android 联网验证"
	}
	return false, "暂时无法读取默认网络"
}

// An unrecognized response is indeterminate, never evidence that a device is offline.
func evaluateProbe(line string) (bool, bool, string) {
	f := strings.Fields(lastLine(line))
	if len(f) != 3 || f[0] != "PP204" {
		return false, false, "手机内检测无结果"
	}
	if f[1] == "http204" || f[2] == "http204" {
		return true, false, ""
	}
	bad := func(t string) bool { return t == "dns" || t == "timeout" || t == "transport" }
	return false, bad(f[1]) && bad(f[2]), "HTTPS " + f[1] + " / " + f[2]
}

func (s *Service) httpsProbe(ctx context.Context, id string) (string, error) {
	name := containerName(id)
	data, err := base64.StdEncoding.DecodeString(net204Dex)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	dex := fmt.Sprintf("/data/local/tmp/pp-net204-%x.dex", sum[:8])
	run := func(args ...string) (string, error) {
		return s.run.Run(ctx, "docker", append([]string{"exec", name}, args...)...)
	}
	// Verify the guest file before every use. The helper has no caller-supplied URLs.
	verify := func() bool {
		output, e := run("sha256sum", dex)
		return e == nil && strings.HasPrefix(strings.TrimSpace(output), fmt.Sprintf("%x ", sum))
	}
	if !verify() {
		f, e := os.CreateTemp("", "pp-net204-*.dex")
		if e != nil {
			return "", e
		}
		defer os.Remove(f.Name())
		_, w := f.Write(data)
		e = f.Close()
		if w != nil {
			return "", w
		}
		if e != nil {
			return "", e
		}
		if _, e = s.run.Run(ctx, "docker", "cp", f.Name(), name+":"+dex); e != nil {
			return "", e
		}
		if _, e = run("chmod", "444", dex); e != nil {
			return "", e
		}
		if !verify() {
			return "", fmt.Errorf("network helper verification failed")
		}
	}
	return run("sh", "-c", `for f in /init.environ.rc /data/system/environ/classpath; do
  while read -r k n v; do [ "$k" = export ] && export "$n=$v"; done < "$f"
done
export CLASSPATH="$1"
exec timeout 15 nsenter --mount=/proc/1/ns/mnt -- app_process / Net204 2>&1`, "net204", dex)
}

func (s *Service) sampleGMS(r *gmsRun) NetStatus {
	r.sample.Lock()
	defer r.sample.Unlock()
	r.mu.Lock()
	rev := r.revision
	proxy := r.proxy
	since := r.since
	r.mu.Unlock()
	n := NetStatus{State: "unknown", Error: "网络状态未知", Boot: r.boot, Revision: rev}
	if r.ctx.Err() != nil {
		return n
	}
	ctx, cancel := context.WithTimeout(r.ctx, 18*time.Second)
	defer cancel()
	out, err := s.run.Run(ctx, "docker", "exec", containerName(r.id), "dumpsys", "connectivity")
	validated, why := activeValidated(out)
	if err != nil {
		why = "暂时无法查询网络"
		validated = false
	}
	n.Validated = validated
	readable := err == nil
	if validated || time.Since(since) > 8*time.Second {
		line, e := s.httpsProbe(ctx, r.id)
		if e != nil {
			line = ""
		}
		n.HTTPS, n.DualFailure, n.Error = evaluateProbe(line)
		if !n.HTTPS && !n.DualFailure && n.Error == "手机内检测无结果" {
			n.State = "unknown"
		} else {
			n.State = "limited"
		}
	} else {
		n.State = "checking"
	}
	if !validated {
		n.Error = why
	}
	if validated && n.HTTPS {
		n.State = "online"
		n.OK = true
		n.Error = ""
	}
	if !readable {
		n.State = "unknown"
		n.OK = false
		n.DualFailure = false
		n.Error = "无法确认默认网络"
	}
	if peek := s.netPeek; peek != nil && peek(r.id) != nil {
		n.State = "unknown"
		n.Error = "网络出口尚未确认"
		n.OK = false
		n.DualFailure = false
	}
	if !n.OK && time.Since(since) < 30*time.Second {
		n.State = "checking"
	}
	snap := s.store.Snapshot()
	p, e := snap.Phone(r.id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil || rev != r.revision || e != nil || proxy != p.ProxyID {
		return NetStatus{State: "unknown"}
	}
	n.At = time.Now().UTC()
	r.net = n
	return n
}

func (s *Service) watchGMS(r *gmsRun, initializing bool) {
	start := time.Now()
	reconnect := wifiRecovery{enabled: initializing}
	for r.ctx.Err() == nil {
		n := s.sampleGMS(r)
		if reconnect.due(n, time.Since(start)) {
			s.retryInitialWifi(r, n)
		}
		delay := 15 * time.Second
		if n.OK {
			delay = 90 * time.Second
		} else if n.State == "checking" {
			delay = 1500 * time.Millisecond
		}
		select {
		case <-r.ctx.Done():
			return
		case <-r.wake:
		case <-time.After(delay):
		}
	}
}

func (s *Service) WaitOnline(ctx context.Context, id string) error {
	st := s.store.Snapshot()
	p, e := st.Phone(id)
	if e != nil {
		return e
	}
	if !managed(*p) {
		return nil
	}
	r := s.currentGMS(id)
	if r == nil {
		return fmt.Errorf("设备未启动")
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	started := time.Now()
	next := started
	for {
		n, _ := r.view()
		if r.ctx.Err() != nil {
			return fmt.Errorf("设备已停止或切换启动批次")
		}
		if n.OK && !n.At.Before(started) && c.Err() == nil {
			snap := s.store.Snapshot()
			cur, err := snap.Phone(id)
			if err == nil && r.matches(cur.ProxyID, n.Revision) && s.State(c, id) == "running" {
				return nil
			}
		}
		if !time.Now().Before(next) {
			r.signal()
			next = time.Now().Add(3 * time.Second)
		}
		select {
		case <-c.Done():
			return fmt.Errorf("等待联网超时，请检查设备网络 %s", n.Error)
		case <-r.ctx.Done():
			return fmt.Errorf("设备已停止或切换启动批次")
		case <-timer.C:
		}
	}
}
