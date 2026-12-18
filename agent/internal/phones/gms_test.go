package phones

import (
	"context"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"testing"
	"time"
)

func TestGMSDefaultNetwork(t *testing.T) {
	out := "Active default network: 100\nNetworkAgentInfo{network{99} IS_VALIDATED\nNetworkAgentInfo{network{100} WIFI CONNECTED"
	if ok, _ := activeValidated(out); ok {
		t.Fatal("accepted a different network")
	}
	if ok, _ := activeValidated(out + " IS_VALIDATED"); !ok {
		t.Fatal("missing validated default")
	}
	for _, c := range []struct {
		line     string
		ok, fail bool
	}{
		{"PP204 http204 unused", true, false}, {"PP204 timeout http204", true, false},
		{"PP204 timeout dns", false, true}, {"PP204 tls unknown", false, false}, {"PP204 http503 timeout", false, false}, {"", false, false},
	} {
		ok, bad, _ := evaluateProbe(c.line)
		if ok != c.ok || bad != c.fail {
			t.Fatal(c)
		}
	}
}
func TestGMSFreezeEvidence(t *testing.T) {
	bad := NetStatus{State: "limited", DualFailure: true}
	for _, c := range []struct {
		name   string
		probes []NetStatus
		pause  bool
	}{
		{"single-host", []NetStatus{{}, {HTTPS: true}, bad}, false},
		{"unknown", []NetStatus{{}, {}, bad}, false},
		{"initialization", []NetStatus{{}, {State: "checking", DualFailure: true}, bad}, false},
		{"recovery", []NetStatus{{}, bad, {HTTPS: true}}, false},
		{"confirmed", []NetStatus{{}, bad, bad}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, k, pause := 0, 0, false
			for _, n := range c.probes {
				f, k, pause = nextEvidence(f, k, false, true, n)
			}
			if pause != c.pause {
				t.Fatalf("bad outcome %d %d", f, k)
			}
		})
	}
	if f, _, _ := nextEvidence(2, 1, false, false, bad); f != 0 {
		t.Fatal("uncertain result must break streak")
	}
}
func TestGMSRunCancellation(t *testing.T) {
	s := new(Service)
	ctx, cancel := context.WithCancel(context.Background())
	r := &gmsRun{ctx: ctx, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	r.reset("proxy1")
	s.gmsRuns.put("a", r)
	r.net.OK = true
	r.reset("proxy2")
	n, _ := r.view()
	if r.matches("proxy1", 1) || n.OK || n.Revision != 2 {
		t.Fatal("stale result")
	}
	go func() { <-ctx.Done(); close(r.done) }()
	if s.endGMS("a") != nil || s.currentGMS("a") != nil || waitGMS(ctx, time.Second) {
		t.Fatal("leaked worker")
	}
}
func TestGMSVersions(t *testing.T) {
	for _, v := range []int{14, 15, 16, 17} {
		for _, g := range []bool{false, true} {
			if managed(store.Phone{AndroidVersion: v, Gapps: g}) != (g && (v == 15 || v == 16)) {
				t.Fatal(v, g)
			}
		}
	}
}
