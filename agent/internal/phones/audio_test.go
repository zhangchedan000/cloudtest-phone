package phones

import (
	"context"
	"strings"
	"testing"
)

func TestAudioDexEmbedded(t *testing.T) {
	if len(audioDex) < 1000 || string(audioDex[:4]) != "dex\n" {
		t.Fatalf("pp-audio.dex 没内嵌好（%d 字节）", len(audioDex))
	}
	dex, sh := audioPaths()
	for _, p := range []string{dex, sh} {
		// 停的时候按 pp-audio- 找进程，路径必须带这个前缀
		if !strings.HasPrefix(p, "/data/local/tmp/pp-audio-") {
			t.Fatalf("路径不对：%s", p)
		}
	}
}

// 同一台手机新开一路会顶掉旧的；只有当前那一路结束时才去手机里停小程序。
func TestAudioTrackerReplace(t *testing.T) {
	var tr audioTracker
	ctx1, c1 := context.WithCancel(context.Background())
	g1 := tr.replace("a", c1)
	_, c2 := context.WithCancel(context.Background())
	g2 := tr.replace("a", c2)
	if ctx1.Err() == nil {
		t.Fatal("新开一路该把旧的取消")
	}
	if tr.finish("a", g1) {
		t.Fatal("被顶掉的旧一路结束时不该去停（会停掉新的）")
	}
	if !tr.finish("a", g2) {
		t.Fatal("当前那一路结束该去停")
	}
	_, c3 := context.WithCancel(context.Background())
	if g := tr.replace("b", c3); g != 1 {
		t.Fatalf("别的手机各算各的：%d", g)
	}
}

func TestMicTracker(t *testing.T) {
	var tr micTracker
	a := &micSession{done: make(chan struct{})}
	b := &micSession{done: make(chan struct{})}
	if old := tr.set("p", a); old != nil {
		t.Fatal("第一次不该有旧的")
	}
	if old := tr.set("p", b); old != a {
		t.Fatal("第二次应顶掉 a")
	}
	if tr.remove("p", a) {
		t.Fatal("a 已经不是当前那一路，不该删掉 b")
	}
	if tr.get("p") != b {
		t.Fatal("当前应是 b")
	}
	close(b.done)
	if tr.get("p") != nil {
		t.Fatal("b 已结束，应当查不到")
	}
}
