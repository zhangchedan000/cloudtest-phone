package phones

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// 手机的声音在电脑上放（2026-12-07 用户要求）。
//
// 手机的扬声器是虚拟的（声音没地方出）。做法和开源投屏工具 scrcpy 一样：在手机里用 app_process 跑一个 9 KB 的小程序
// （tools/audio/Audio.java，编译结果 pp-audio.dex 内嵌在这里），以 shell 身份录安卓自带的「Remote Submix」虚拟声道
// （正在播放的声音都在这里），编成 Opus 写到标准输出；管家原样转给管理页，浏览器 / 客户端解码播放。
// 不装 App、不改镜像、不重启手机；安卓 11 以上都行。格式见 Audio.java 开头。
//
// 踩坑：开了真 SELinux 的手机，docker exec 进去的进程身份是宿主机的 kernel，找不到音频服务
// （logcat「cannot register service notification android.media.IAudioFlingerService」、dmesg avc denied find）。
// 要经命令小助手（phoneCommand 会自动走）在手机自己的 SELinux 身份里跑。

//go:embed pp-audio.dex
var audioDex []byte

// audioWrapper 补上 app_process 需要的环境变量再运行小程序（同 clipWrapper，踩坑 #30 / #171）。$1 = dex 路径，其余是参数。
const audioWrapper = `for f in /init.environ.rc /data/system/environ/classpath; do
  while read -r k n v; do [ "$k" = export ] && export "$n=$v"; done < "$f"
done
export CLASSPATH="$1"; shift
NS=
command -v nsenter >/dev/null 2>&1 && NS="nsenter --mount=/proc/1/ns/mnt --"
exec $NS app_process / Audio "$@"
`

// audioPaths 容器里的小程序和启动脚本路径；文件名带内容的哈希，升级后自动换新的。
// 停的时候按命令行最后那个标记（playTag / micTag）找：exec 之后进程命令行里只剩 app_process 的参数，没有脚本 / dex 路径。
func audioPaths() (dex, sh string) {
	sum := sha256.Sum256(append(append([]byte{}, audioDex...), audioWrapper...))
	tag := hex.EncodeToString(sum[:4])
	return "/data/local/tmp/pp-audio-" + tag + ".dex", "/data/local/tmp/pp-audio-" + tag + ".sh"
}

// ensureAudioTool 小程序不在手机里就放进去（重置 / 刷机会清空 /data/local/tmp）。
func (s *Service) ensureAudioTool(ctx context.Context, name string) (dex, sh string, err error) {
	dex, sh = audioPaths()
	if _, err := s.run.Run(ctx, "docker", "exec", name, "test", "-f", sh); err == nil {
		return dex, sh, nil
	}
	dir := filepath.Join(s.cfg.DataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	for remote, content := range map[string][]byte{dex: audioDex, sh: []byte(audioWrapper)} {
		f, err := os.CreateTemp(dir, "audio-*")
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
			return "", "", fmt.Errorf("声音工具传进手机失败：%v", werr)
		}
	}
	// 小程序会切成 shell 用户，dex 要让它能读
	_, _ = s.run.Run(ctx, "docker", "exec", name, "chmod", "644", dex, sh)
	return dex, sh, nil
}

// 进程标记：放在小程序参数最后（小程序不看它），pkill -f 按它停对应那一路，不会误停另一路。
const (
	playTag = "pp-audio-play"
	micTag  = "pp-audio-mic"
)

// audioTracker 每台手机同时只录一路声音：新开的一路顶掉旧的（两个窗口看同一台时，后开的出声）。
type audioTracker struct {
	mu  sync.Mutex
	gen map[string]uint64
	cur map[string]context.CancelFunc
}

func (t *audioTracker) replace(id string, cancel context.CancelFunc) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gen == nil {
		t.gen, t.cur = map[string]uint64{}, map[string]context.CancelFunc{}
	}
	if old := t.cur[id]; old != nil {
		old()
	}
	t.gen[id]++
	t.cur[id] = cancel
	return t.gen[id]
}

// finish 这一路结束；返回它是不是还是当前那一路（是才去手机里停小程序，免得把新的一路也停了）。
func (t *audioTracker) finish(id string, gen uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gen[id] != gen {
		return false
	}
	delete(t.cur, id)
	return true
}

// AudioStream 把手机正在播放的声音（Opus）写到 w，直到 ctx 结束或手机那头出错。started 在开始写之前调一次（好先发响应头）。
func (s *Service) AudioStream(ctx context.Context, id string, w io.Writer, started func()) error {
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	gen := s.audio.replace(id, cancel)
	name := containerName(id)
	stop := func() { _, _ = s.run.Run(context.Background(), "docker", "exec", name, "pkill", "-f", playTag) }
	defer func() {
		if s.audio.finish(id, gen) {
			stop()
		}
	}()
	dex, sh, err := s.ensureAudioTool(ctx, name)
	if err != nil {
		return err
	}
	stop() // 顶掉手机里还在录的旧一路（被取消的 docker exec / 小助手连接不一定连带杀掉手机里的进程）
	cmd := s.phoneCommand(ctx, id, "sh", sh, dex, "opus", "64000", playTag)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("启动声音失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动声音失败：%w", err)
	}
	if started != nil {
		started()
	}
	_, _ = io.Copy(w, out)
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}
