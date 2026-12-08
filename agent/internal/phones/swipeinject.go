package phones

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// swipeInject 像真手指一样滑一下（经手机 SELinux 身份跑注入小程序）。失败返回错误，调用方退回 `input swipe`。
func (s *Service) swipeInject(ctx context.Context, id string, req InputRequest) error {
	name := containerName(id)
	dex, sh, err := s.ensureSwipeTool(ctx, name)
	if err != nil {
		return err
	}
	d := req.Duration
	if d <= 0 {
		d = 300
	}
	if d > 5000 {
		d = 5000
	}
	cmd := s.phoneCommand(ctx, id, "sh", sh, dex, "swipe",
		strconv.Itoa(req.X), strconv.Itoa(req.Y), strconv.Itoa(req.X2), strconv.Itoa(req.Y2), strconv.Itoa(d))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("滑动注入失败：%v %s", err, out)
	}
	return nil
}
