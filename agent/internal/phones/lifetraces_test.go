package phones

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// lifeRunner 假装手机：adb 都能连上；灌数据的 adb shell 前 failN 次像 adbd 重启那样断掉（exit 255）。
type lifeRunner struct {
	fakeRunner
	failN   int
	injects int
	onFail  func()
}

func (r *lifeRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	_, _ = r.fakeRunner.Run(ctx, name, args...)
	if name == "adb" && len(args) == 4 && args[0] == "-s" && args[2] == "shell" {
		if args[3] == "echo pp_ready" {
			return "pp_ready", nil
		}
		r.injects++
		if r.injects <= r.failN {
			if r.onFail != nil {
				r.onFail()
			}
			return "", errors.New("exit status 255")
		}
		return "pp_life_ok", nil
	}
	return "", nil
}

func lifeSetup(t *testing.T, adb bool) (*Service, *store.Store, *lifeRunner) {
	t.Helper()
	old := lifeRetryWait
	lifeRetryWait = 0
	t.Cleanup(func() { lifeRetryWait = old })
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = os.MkdirAll(filepath.Join(home, ".android"), 0o700)
	_ = os.WriteFile(filepath.Join(home, ".android", "adbkey.pub"), []byte(strings.Repeat("k", 200)), 0o600)
	svc, _, st := newTestService(t, true, "software")
	r := &lifeRunner{}
	svc.run = r
	if err := st.Update(func(s *store.State) error {
		s.Phones = append(s.Phones, store.Phone{ID: "a", IP: "10.88.0.5", Adb: adb})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return svc, st, r
}

func (r *lifeRunner) has(sub string) bool {
	for _, c := range r.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

// adb 中途断一下（有人开关 USB 调试，adbd 重启）：重连再灌，成功后记 marker（踩坑 #214）。
func TestLifeTracesRetryAfterADBDrop(t *testing.T) {
	svc, _, r := lifeSetup(t, false)
	r.failN = 1
	svc.seedContactsCalls(context.Background(), "a", store.Phone{ID: "a", IP: "10.88.0.5"}, "pp-a")
	if r.injects != 2 || !r.has("touch "+lifeMarker) {
		t.Fatalf("断一次应重灌成功并记 marker：灌了 %d 次\n%s", r.injects, strings.Join(r.calls, "\n"))
	}
	// 一直断：最多 3 次，不记 marker
	svc, _, r = lifeSetup(t, false)
	r.failN = 99
	svc.seedContactsCalls(context.Background(), "a", store.Phone{ID: "a", IP: "10.88.0.5"}, "pp-a")
	if r.injects != 3 || r.has("touch "+lifeMarker) {
		t.Fatalf("一直失败应试 3 次、不记 marker：%d", r.injects)
	}
}

// 灌数据：原来关着、用户也没动——临时单独拉起 adbd 注入，完事停掉，且全程绝不碰 app 可见的
// Settings.Global.adb_enabled（探针会读它，置 1 就是破绽，踩坑 #245）。中途用户开了 USB 调试则别给停掉。
func TestLifeTracesKeepsUserADBChoice(t *testing.T) {
	svc, _, r := lifeSetup(t, false)
	svc.seedContactsCalls(context.Background(), "a", store.Phone{ID: "a", IP: "10.88.0.5"}, "pp-a")
	if r.has("adb_enabled") {
		t.Fatal("绝不能动 Settings.Global.adb_enabled（探针会读到=破绽）")
	}
	if !r.has("setprop ctl.start adbd") {
		t.Fatal("原来关着：应临时拉起 adbd 注入")
	}
	if !r.has("setprop ctl.stop adbd") {
		t.Fatal("原来关着、用户也没动：灌完应停掉临时拉起的 adbd")
	}
	// 灌数据期间用户在管理页打开了 USB 调试：完事别给停掉
	svc, st, r := lifeSetup(t, false)
	r.failN = 1
	r.onFail = func() {
		_ = st.Update(func(s *store.State) error { s.Phones[0].Adb = true; return nil })
	}
	svc.seedContactsCalls(context.Background(), "a", store.Phone{ID: "a", IP: "10.88.0.5"}, "pp-a")
	if r.has("setprop ctl.stop adbd") {
		t.Fatal("用户中途打开了 USB 调试，不该把 adbd 停掉")
	}
}
