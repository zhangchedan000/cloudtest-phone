package phones

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"testing"
)

type nopIn struct{ strings.Builder }

func (*nopIn) Close() error { return nil }

func TestLiveTouchGuards(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	svc.cfg.Sensors = true
	ctx := context.Background()
	if err := svc.liveTouch(ctx, "a", InputRequest{Kind: "touchcancel"}); err != nil {
		t.Fatal("没有在拖时取消应是空操作：", err)
	}
	for _, r := range []InputRequest{
		{Kind: "touchmove", Points: [][3]int{{1, 2, 3}}}, // 没按下就移动
		{Kind: "touchup"}, // 没按下就松手
		{Kind: "touchmove", Points: [][3]int{{-1, 2, 3}}},    // 时间不对
		{Kind: "touchmove", Points: [][3]int{{1, 20000, 3}}}, // 坐标出界
		{Kind: "touchdown", X: -1},                           // 坐标出界
		{Kind: "touchmove", Points: make([][3]int, 401)},     // 点太多
	} {
		if err := svc.liveTouch(ctx, "a", r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 应报参数不对：%v", r.Kind, err)
		}
	}
	svc.cfg.Sensors = false
	if err := svc.liveTouch(ctx, "a", InputRequest{Kind: "touchdown"}); err == nil {
		t.Error("没有触摸屏应报错，好让页面退回老办法")
	}
}

func TestSwiperAsk(t *testing.T) {
	in := &nopIn{}
	sw := &swiper{in: in, out: bufio.NewReader(strings.NewReader("ok\nerr 没有按下的手指\n"))}
	if err := sw.ask("touch b 1 2"); err != nil || in.String() != "touch b 1 2\n" {
		t.Fatal(err, in.String())
	}
	if err := sw.ask("touch m 1 2 3"); err == nil || errors.Is(err, errSwiperGone) {
		t.Fatal("手机报错应原样返回：", err)
	}
	if err := sw.ask("touch c"); !errors.Is(err, errSwiperGone) {
		t.Fatal("连接断了应认出来：", err)
	}
}
