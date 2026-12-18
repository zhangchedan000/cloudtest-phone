package phones

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/docker"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"testing"
	"time"
)

type qaDocker struct {
	*fakeDocker
	paused bool
}

func (d *qaDocker) InspectContainer(c context.Context, n string) (*docker.ContainerInfo, error) {
	info, e := d.fakeDocker.InspectContainer(c, n)
	if e == nil && d.paused {
		info.State.Status = "paused"
	}
	return info, e
}

type qaNetwork struct {
	fakeRunner
	d       *qaDocker
	probe   string
	blocked bool
}

func (q *qaNetwork) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "docker" && len(args) > 1 {
		switch args[0] {
		case "pause":
			q.d.paused = true
			return "", nil
		case "unpause":
			if q.blocked {
				return "", errors.New("busy")
			}
			q.d.paused = false
			return "", nil
		}
		if len(args) > 2 {
			switch args[2] {
			case "sha256sum":
				b, _ := base64.StdEncoding.DecodeString(net204Dex)
				return fmt.Sprintf("%x  file", sha256.Sum256(b)), nil
			case "dumpsys":
				return "Active default network: 101\nNetworkAgentInfo{network{101} IS_VALIDATED", nil
			}
			if len(args) > 5 && args[5] == "net204" {
				return q.probe, nil
			}
		}
	}
	return q.fakeRunner.Run(ctx, name, args...)
}
func TestGMSAutomaticStandby(t *testing.T) {
	for _, v := range []int{15, 16} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			t.Setenv("PP_GMS_OBSERVE", "0")
			ctx := context.Background()
			s, d, st := newTestService(t, true, "mali")
			p := store.Phone{ID: "qa", AndroidVersion: v, Gapps: true, ProxyID: "test"}
			if e := st.Update(func(x *store.State) error { x.Phones = []store.Phone{p}; return nil }); e != nil {
				t.Fatal(e)
			}
			fd := &qaDocker{fakeDocker: d}
			s.docker = fd
			q := &qaNetwork{d: fd, probe: "PP204 timeout http204"}
			s.run = q
			name := containerName(p.ID)
			d.running[name] = true
			d.created[name] = docker.ContainerSpec{Name: name}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			r := &gmsRun{ctx: runCtx, id: p.ID, boot: "boot", cancel: cancel, done: make(chan struct{})}
			close(r.done)
			r.reset(p.ProxyID)
			r.since = time.Now().Add(-time.Minute)
			s.gmsRuns.put(p.ID, r)
			pass, sure := false, true
			s.SetNodeProbe(func(context.Context, string) (bool, bool) { return pass, sure })
			round := func(n int) {
				for i := 0; i < n; i++ {
					s.netFreezeRound(ctx)
				}
			}
			round(4)
			if fd.paused {
				t.Fatal("a single destination triggered pause")
			}
			q.probe = "PP204 timeout dns"
			round(2)
			sure = false
			round(1)
			sure = true
			round(1)
			if fd.paused {
				t.Fatal("indeterminate sample must reset counters")
			}
			round(2)
			if !fd.paused || !frozen(t, s, p.ID) {
				t.Fatal("not paused on confirmed loss")
			}
			pass = true
			q.blocked = true
			round(2)
			if !fd.paused || !frozen(t, s, p.ID) {
				t.Fatal("lost resume intent")
			}
			q.blocked = false
			round(2)
			if fd.paused || frozen(t, s, p.ID) {
				t.Fatal("retry did not resume")
			}
			fd.paused = true
			round(3)
			if !fd.paused {
				t.Fatal("manual pause overridden")
			}
		})
	}
}
