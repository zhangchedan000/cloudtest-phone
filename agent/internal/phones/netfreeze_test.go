package phones

import (
	"context"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// fakeFreezeEnv 断网自动待机的测试替身：手机状态、节点通不通都由测试控制。
type fakeFreezeEnv struct {
	state map[string]string // 手机 id → 状态
	nodes map[string]bool   // 代理 id → 通不通
	sure  bool
	calls []string
	tests int
}

func newFreezeSvc(t *testing.T, phones ...store.Phone) (*Service, *fakeFreezeEnv) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *store.State) error { s.Phones = append(s.Phones, phones...); return nil }); err != nil {
		t.Fatal(err)
	}
	env := &fakeFreezeEnv{state: map[string]string{}, nodes: map[string]bool{}, sure: true}
	svc := &Service{store: st}
	svc.nf.ops = &netFreezeOps{
		state: func(_ context.Context, id string) string { return env.state[id] },
		suspend: func(_ context.Context, id string) error {
			env.calls = append(env.calls, "suspend "+id)
			env.state[id] = "suspended"
			return nil
		},
		resume: func(_ context.Context, id string) error {
			env.calls = append(env.calls, "resume "+id)
			env.state[id] = "running"
			return nil
		},
		start: func(_ context.Context, id string) error {
			env.calls = append(env.calls, "start "+id)
			env.state[id] = "running"
			return nil
		},
	}
	svc.SetNodeProbe(func(_ context.Context, proxyID string) (bool, bool) {
		env.tests++
		return env.nodes[proxyID], env.sure
	})
	return svc, env
}

func frozen(t *testing.T, svc *Service, id string) bool {
	t.Helper()
	st := svc.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil {
		t.Fatal(err)
	}
	return p.NetFrozen
}

func rounds(svc *Service, n int) {
	for i := 0; i < n; i++ {
		svc.netFreezeRound(context.Background())
	}
}

func TestNetFreezeSuspendsAfterThreeFailsAndThawsWhenNodeBack(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", Name: "A", ProxyID: "p1"})
	env.state["a"] = "running"
	rounds(svc, 2)
	if len(env.calls) != 0 || frozen(t, svc, "a") {
		t.Fatalf("两轮不通还不该冻：%v", env.calls)
	}
	rounds(svc, 1)
	if len(env.calls) != 1 || env.calls[0] != "suspend a" || !frozen(t, svc, "a") {
		t.Fatalf("第三轮该待机并标记：%v frozen=%v", env.calls, frozen(t, svc, "a"))
	}
	rounds(svc, 3) // 还是不通：不动
	if len(env.calls) != 1 {
		t.Fatalf("节点没恢复不该恢复：%v", env.calls)
	}
	env.nodes["p1"] = true
	rounds(svc, 1)
	if len(env.calls) != 1 {
		t.Fatalf("通一轮还不该恢复：%v", env.calls)
	}
	rounds(svc, 1)
	if len(env.calls) != 2 || env.calls[1] != "resume a" || frozen(t, svc, "a") {
		t.Fatalf("连续两轮通该恢复并清标记：%v", env.calls)
	}
}

func TestNetFreezeThawsAfterProxySwitched(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", ProxyID: "bad"})
	env.state["a"] = "running"
	env.nodes["good"] = true
	rounds(svc, 3)
	if !frozen(t, svc, "a") {
		t.Fatal("该冻住")
	}
	// 用户在管理页换了代理
	_ = svc.store.Update(func(s *store.State) error { s.Phones[0].ProxyID = "good"; return nil })
	rounds(svc, 2)
	if env.state["a"] != "running" || frozen(t, svc, "a") {
		t.Fatalf("换了能用的代理该自动恢复：%v", env.calls)
	}
}

func TestNetFreezeStartsColdPhone(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", ProxyID: "p1", NetFrozen: true, StandbyMode: "cold"})
	env.state["a"] = "stopped"
	env.nodes["p1"] = true
	rounds(svc, 2)
	if len(env.calls) != 1 || env.calls[0] != "start a" {
		t.Fatalf("冻着时被下沉成休眠的，网通了该开机：%v", env.calls)
	}
}

func TestNetFreezeIgnoresUnsureAndDirect(t *testing.T) {
	svc, env := newFreezeSvc(t,
		store.Phone{ID: "a", ProxyID: "p1"},
		store.Phone{ID: "b", ProxyID: DirectDevProxyID},
		store.Phone{ID: "c"})
	env.state["a"], env.state["b"], env.state["c"] = "running", "running", "running"
	env.sure = false // mihomo 连不上
	rounds(svc, 5)
	if len(env.calls) != 0 {
		t.Fatalf("结果不可信 / 直连的不该动：%v", env.calls)
	}
}

func TestNetFreezeTestsSharedProxyOncePerRound(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", ProxyID: "p1"}, store.Phone{ID: "b", ProxyID: "p1"})
	env.state["a"], env.state["b"] = "running", "running"
	env.nodes["p1"] = true
	rounds(svc, 1)
	if env.tests != 1 {
		t.Fatalf("同一个代理一轮只测一次，测了 %d 次", env.tests)
	}
}

func TestNetFreezeUserActionDropsFlag(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", ProxyID: "p1", NetFrozen: true})
	env.state["a"] = "stopped" // 用户关机了（不是下沉）
	rounds(svc, 1)
	if frozen(t, svc, "a") || len(env.calls) != 0 {
		t.Fatalf("用户关了机，标记该作废且不拉起：%v", env.calls)
	}
}

func TestNetFreezeDisableResumesFrozen(t *testing.T) {
	svc, env := newFreezeSvc(t, store.Phone{ID: "a", ProxyID: "p1", NetFrozen: true})
	env.state["a"] = "suspended"
	if !svc.NetFreezeEnabled() {
		t.Fatal("默认该开")
	}
	if err := svc.SetNetFreeze(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if svc.NetFreezeEnabled() || env.state["a"] != "running" || frozen(t, svc, "a") {
		t.Fatalf("关掉时该恢复被冻的：%v", env.calls)
	}
	env.state["a"] = "running"
	rounds(svc, 5)
	if len(env.calls) != 1 {
		t.Fatalf("关掉后不该再冻：%v", env.calls)
	}
}
