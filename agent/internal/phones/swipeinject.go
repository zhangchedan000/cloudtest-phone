package phones

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 让滑动 / 滚动看起来像真手指而不是注入命令（踩坑 #228，接 #179 / #181）。
//
// 点击、右键拖拽走手机里那块真 uinput 触摸屏（internal/touch，fts_ts），每次压力/接触面积都不同；
// 唯独滑动一直走安卓自带 `input swipe`——合成的 MotionEvent 压力恒为 1.0、来源设备号不是那块触摸屏，
// App 把滑动和点击一比就看出滑动是注入。但滑动不能改回真 evdev 触摸屏：谷歌桌面会把真触摸屏的注入滑动
// 误判成长按弹菜单（踩坑 #181）。
//
// 做法（照 scrcpy / 魔云腾 rfsd 的 InputManager.injectInputEvent）：还是框架注入（不碰 #181 的桌面坑），
// 但把 MotionEvent 做得像真手指——FINGER、压力/面积抖动、人手曲线，来源设备号顶成 fts_ts 和点击对齐。
// 小程序 tools/swipe/Swipe.java，编译成 pp-swipe.dex 内嵌在这里；跑不起来（老镜像/个别版本）就退回 `input swipe`。

//go:embed pp-swipe.dex
var swipeDex []byte

// swipeWrapper 补上 app_process 需要的环境变量再运行小程序（同 audioWrapper，踩坑 #30 / #171）。$1 = dex 路径，其余是参数。
const swipeWrapper = `for f in /init.environ.rc /data/system/environ/classpath; do
  while read -r k n v; do [ "$k" = export ] && export "$n=$v"; done < "$f"
done
export CLASSPATH="$1"; shift
NS=
command -v nsenter >/dev/null 2>&1 && NS="nsenter --mount=/proc/1/ns/mnt --"
exec $NS app_process / Swipe "$@"
`

func swipePaths() (dex, sh string) {
	sum := sha256.Sum256(append(append([]byte{}, swipeDex...), swipeWrapper...))
	tag := hex.EncodeToString(sum[:4])
	return "/data/local/tmp/pp-swipe-" + tag + ".dex", "/data/local/tmp/pp-swipe-" + tag + ".sh"
}

// ensureSwipeTool 小程序不在手机里就放进去（重置 / 刷机会清空 /data/local/tmp）。
func (s *Service) ensureSwipeTool(ctx context.Context, name string) (dex, sh string, err error) {
	dex, sh = swipePaths()
	if _, err := s.run.Run(ctx, "docker", "exec", name, "test", "-f", sh); err == nil {
		return dex, sh, nil
	}
	dir := filepath.Join(s.cfg.DataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	for remote, content := range map[string][]byte{dex: swipeDex, sh: []byte(swipeWrapper)} {
		f, err := os.CreateTemp(dir, "swipe-*")
		if err != nil {
			return "", "", err
		}
		_, werr := f.Write(content)
		_ = f.Close()
		if werr == nil {
			var out string
			out, werr = s.run.Run(ctx, "docker", "cp", f.Name(), name+":"+remote)
			if werr != nil {
				werr = fmt.Errorf("%v %s", werr, out)
			}
		}
		_ = os.Remove(f.Name())
		if werr != nil {
			return "", "", fmt.Errorf("滑动工具传进手机失败：%v", werr)
		}
	}
	// 小程序会切成 shell 用户，dex 要让它能读
	_, _ = s.run.Run(ctx, "docker", "exec", name, "chmod", "644", dex, sh)
	return dex, sh, nil
}

// 常驻注入器（滚轮跟手，踩坑 #266）：以前每滑一下都 docker exec 查一遍小程序、再新起一个 app_process（Java 虚拟机），
// Q1 实测光启动就 1.2 秒，滚轮一下一下要 1.5 秒才动。现在每台手机起一个常驻的（Swipe serve），一直读标准输入，
// 滑一下只写一行、等它回 ok——只剩滑动本身的时长。它挂了（手机关机 / 重启 / 出错）下次自动重起；起不来退回一次性的老路。
type swiper struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader

	live  int         // 正在跟手的那一次（0 = 没有）
	seq   int         // 每次按下加一
	timer *time.Timer // 太久没动静自动松手
}

type swiperPool struct {
	mu sync.Mutex
	m  map[string]*swiper
}

func (p *swiperPool) get(id string) *swiper {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]*swiper{}
	}
	sw := p.m[id]
	if sw == nil {
		sw = &swiper{}
		p.m[id] = sw
	}
	return sw
}

// stop 关掉常驻进程（调用方持有 sw.mu）。
func (sw *swiper) stop() {
	sw.endLive()
	if sw.cmd == nil {
		return
	}
	_ = sw.in.Close()
	if sw.cmd.Process != nil {
		_ = sw.cmd.Process.Kill()
	}
	go func(c *exec.Cmd) { _ = c.Wait() }(sw.cmd)
	sw.cmd, sw.in, sw.out = nil, nil, nil
}

// readLine 等一行回复，超时算失败。
func (sw *swiper) readLine(timeout time.Duration) (string, error) {
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	r := sw.out
	go func() {
		l, err := r.ReadString('\n')
		ch <- res{strings.TrimSpace(l), err}
	}()
	select {
	case x := <-ch:
		return x.line, x.err
	case <-time.After(timeout):
		return "", errors.New("等回复超时")
	}
}

// startSwiper 起常驻注入器，等它回 ready（调用方持有 sw.mu）。
func (s *Service) startSwiper(sw *swiper, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	dex, sh, err := s.ensureSwipeTool(ctx, containerName(id))
	cancel()
	if err != nil {
		return err
	}
	// 进程活得比请求久：用 Background，不跟着某一次请求取消。
	cmd := s.phoneCommand(context.Background(), id, "sh", sh, dex, "serve")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	sw.cmd, sw.in, sw.out = cmd, in, bufio.NewReader(out)
	for {
		line, err := sw.readLine(10 * time.Second)
		if err != nil {
			sw.stop()
			return fmt.Errorf("常驻滑动注入器没起来：%v", err)
		}
		if line == "ready" {
			return nil
		}
	}
}

// swipeResident 用常驻注入器滑一下。
func (s *Service) swipeResident(id string, x1, y1, x2, y2, d int) error {
	sw := s.swipers.get(id)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if sw.cmd == nil {
			if err := s.startSwiper(sw, id); err != nil {
				return err
			}
		}
		sw.endLive() // 小程序收到滑动会先松开没松的手指
		line := fmt.Sprintf("swipe %d %d %d %d %d\n", x1, y1, x2, y2, d)
		if _, err := io.WriteString(sw.in, line); err != nil {
			sw.stop() // 进程没了（手机重启过），重起再试一次
			continue
		}
		reply, err := sw.readLine(time.Duration(d)*time.Millisecond + 5*time.Second)
		if err != nil {
			sw.stop()
			continue
		}
		if reply == "ok" {
			return nil
		}
		return fmt.Errorf("滑动注入失败：%s", reply)
	}
	return errors.New("常驻滑动注入器连不上")
}

// endLive 这次跟手结束（调用方持有 sw.mu）。
func (sw *swiper) endLive() {
	sw.live = 0
	if sw.timer != nil {
		sw.timer.Stop()
		sw.timer = nil
	}
}

// ask 写一行、等一行回复（调用方持有 sw.mu）。连不上返回 errSwiperGone。
func (sw *swiper) ask(line string) error {
	if _, err := io.WriteString(sw.in, line+"\n"); err != nil {
		return errSwiperGone
	}
	reply, err := sw.readLine(5 * time.Second)
	if err != nil {
		return errSwiperGone
	}
	if reply != "ok" {
		return errors.New(reply)
	}
	return nil
}

var errSwiperGone = errors.New("常驻滑动注入器断开了")

// liveTouchTTL 跟手时超过这么久没有任何动静（浏览器关了、断网）就自动松手；管理页按着不动时会定时报平安。
const liveTouchTTL = 20 * time.Second

// liveTouch 左键实时跟手（踩坑 #284）：以前左键拖动要等松手才把整段滑动一次发给手机，拖的过程中画面不动，
// 滑块、拖进度条这类要看着画面拖的操作没法用。现在按下、移动、松手分开发，走常驻注入器（框架注入，
// 不是真触摸屏，避开 #181 谷歌桌面误判长按）。
//
//	touchwarm   先把常驻注入器起好（打开手机窗口时），第一下不用等
//	touchdown   在 X,Y 按下
//	touchmove   走 Points 里的点：[离按下多少毫秒, x, y]
//	touchup     走完 Points 再松手
//	touchcancel 取消
func (s *Service) liveTouch(ctx context.Context, id string, req InputRequest) error {
	if !s.cfg.Sensors {
		return fmt.Errorf("%w：没有虚拟触摸屏，用不了实时跟手", ErrInvalid)
	}
	if len(req.Points) > 400 {
		return fmt.Errorf("%w：一次的点太多", ErrInvalid)
	}
	var pts strings.Builder
	for _, p := range req.Points {
		if p[0] < 0 || p[0] > 3600_000 || p[1] < 0 || p[1] > 10000 || p[2] < 0 || p[2] > 10000 {
			return fmt.Errorf("%w：坐标超出范围", ErrInvalid)
		}
		fmt.Fprintf(&pts, " %d %d %d", p[0], p[1], p[2])
	}
	sw := s.swipers.get(id)
	if req.Kind == "touchdown" || req.Kind == "touchwarm" {
		if req.X < 0 || req.X > 10000 || req.Y < 0 || req.Y > 10000 {
			return fmt.Errorf("%w：坐标超出范围", ErrInvalid)
		}
		if err := s.requireRunning(ctx, id, true); err != nil {
			return err
		}
		sw.mu.Lock()
		defer sw.mu.Unlock()
		for attempt := 0; ; attempt++ {
			if sw.cmd == nil {
				if err := s.startSwiper(sw, id); err != nil {
					return err
				}
			}
			line := fmt.Sprintf("touch b %d %d", req.X, req.Y)
			if req.Kind == "touchwarm" {
				if sw.live != 0 {
					return nil
				}
				line = "touch c" // 没有手指按着时什么也不做，只确认它还活着
			}
			err := sw.ask(line)
			if errors.Is(err, errSwiperGone) && attempt == 0 {
				sw.stop() // 手机重启过，重起再试一次
				continue
			}
			if err != nil {
				sw.stop()
				return err
			}
			break
		}
		if req.Kind == "touchwarm" {
			return nil
		}
		sw.endLive()
		sw.seq++
		n := sw.seq
		sw.live = n
		sw.timer = time.AfterFunc(liveTouchTTL, func() {
			sw.mu.Lock()
			defer sw.mu.Unlock()
			if sw.live != n || sw.cmd == nil {
				return
			}
			sw.endLive()
			if sw.ask("touch c") != nil {
				sw.stop() // 停掉它自己也会松手
			}
		})
		return nil
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.live == 0 || sw.cmd == nil {
		if req.Kind == "touchcancel" {
			return nil
		}
		return fmt.Errorf("%w：没有进行中的拖动", ErrInvalid)
	}
	op := map[string]string{"touchmove": "m", "touchup": "u", "touchcancel": "c"}[req.Kind]
	err := sw.ask("touch " + op + pts.String())
	if err != nil {
		sw.stop()
		return err
	}
	if op == "m" {
		sw.timer.Reset(liveTouchTTL)
	} else {
		sw.endLive()
	}
	return nil
}

// swipeInject 像真手指一样滑一下（经手机 SELinux 身份跑注入小程序）。先走常驻注入器；不行再一次性起一个；
// 都失败返回错误，调用方退回 `input swipe`。
func (s *Service) swipeInject(ctx context.Context, id string, req InputRequest) error {
	d := req.Duration
	if d <= 0 {
		d = 300
	}
	if d > 5000 {
		d = 5000
	}
	if err := s.swipeResident(id, req.X, req.Y, req.X2, req.Y2, d); err == nil {
		return nil
	}
	name := containerName(id)
	dex, sh, err := s.ensureSwipeTool(ctx, name)
	if err != nil {
		return err
	}
	cmd := s.phoneCommand(ctx, id, "sh", sh, dex, "swipe",
		strconv.Itoa(req.X), strconv.Itoa(req.Y), strconv.Itoa(req.X2), strconv.Itoa(req.Y2), strconv.Itoa(d))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("滑动注入失败：%v %s", err, out)
	}
	return nil
}
