// Package selfupdate 管家「在线升级」：从 GitHub 拉最新预编译管家程序，校验后换新重启。
//
// 2026-11-27 用户要求：做一个一键在线升级，以后不用手动上板。
//
// 流程（和 host/install-agent.sh / host/board/install.sh 的「备份→换新→重启→体检→回滚」一致，
// 只是搬进管家自己，板子(OpenRC) 和服务器(systemd) 都能用，不依赖具体脚本）：
//  1. 下载 tools/dist/prism-phone-agent-arm64.gz + .sha256，SHA256 校验；
//  2. 解压成 <当前程序>.new，chmod +x，跑一下 -version 确认能运行（架构对）；
//  3. 和当前版本比，一样就不升；
//  4. 丢一个独立的后台脚本去做：备份当前程序→换成新的→重启服务→体检 /api/health→起不来就换回旧的。
//     脚本脱离管家进程（setsid），这样重启杀掉管家也不影响换新。
package selfupdate

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Base 预编译件在 GitHub raw 上的根地址（板子/服务器都从这里取；install.sh 用的是同一个）。
// 可用环境变量 PP_UPDATE_BASE 覆盖（比如换成自己的镜像站）。
func Base() string {
	if b := strings.TrimRight(os.Getenv("PP_UPDATE_BASE"), "/"); b != "" {
		return b
	}
	return "https://raw.githubusercontent.com/zhangchedan000/cloudtest-phone/main"
}

const (
	gzPath  = "tools/dist/prism-phone-agent-arm64.gz"
	shaPath = "tools/dist/prism-phone-agent-arm64.gz.sha256"
	verPath = "tools/dist/prism-phone-agent-arm64.version"
)

// OutProxy 管家自己上网的本地代理（网络模块 pp-out 入口，例如 http://127.0.0.1:7897）；空 = 只直连。
// 板子在国内直连时 GitHub 经常卡死（踩坑 #217），先走这个入口（它自己会先试直连、不通再挑能用的节点），
// 入口不可用（网络模块没开 / mihomo 没起来）再退回直连。main 里设置。
var OutProxy string

// noCache 给地址加个时间戳参数，绕过 GitHub raw 的 5 分钟缓存（max-age=300）：
// 刚发布完的 5 分钟内板子查到的还是旧版本号，页面就说「已是最新」（2026-12-07 用户碰到）；
// 升级包和校验文件也一起绕，免得新旧混着下、校验对不上。
func noCache(u string) string {
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "t=" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// httpGet 取一个文件（小文件用；带超时）。不走缓存。
func httpGet(ctx context.Context, u string) ([]byte, error) {
	u = noCache(u)
	if OutProxy != "" {
		if pu, err := url.Parse(OutProxy); err == nil {
			c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
			b, err := get(ctx, c, u)
			if err == nil {
				return b, nil
			}
			if ctx.Err() != nil {
				return nil, err
			}
		}
	}
	return get(ctx, http.DefaultClient, u)
}

func get(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载 %s 失败：HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}

// Latest 查 GitHub 上最新管家版本（读 .version 小文件；取不到就报错）。
func Latest(ctx context.Context) (string, error) {
	b, err := httpGet(ctx, Base()+"/"+verPath)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("最新版本号是空的")
	}
	return v, nil
}

// Status 升级状态：当前版本、最新版本、能不能升。
type Status struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	CanUpdate bool   `json:"canUpdate"`
	Note      string `json:"note,omitempty"`
}

// Check 查当前能不能升级（current 传正在跑的版本号 main.version）。
func Check(ctx context.Context, current string) Status {
	s := Status{Current: current}
	latest, err := Latest(ctx)
	if err != nil {
		s.Note = "连不上更新服务器：" + err.Error()
		return s
	}
	s.Latest = latest
	// 版本号是 git describe（如 a1b2c3d 或 a1b2c3d-dirty）；不一样就认为能升。
	s.CanUpdate = latest != current && current != "" && current != "dev"
	if s.CanUpdate && (strings.Contains(current, "-qa") || strings.Contains(current, "-v2qa") || strings.HasSuffix(current, "-dirty")) {
		s.Note = "当前为测试版，切换至正式版可能回退部分功能。"
	}
	if !s.CanUpdate && latest == current {
		s.Note = "已是最新版本"
	}
	return s
}

// Start 开始升级。current = 正在跑的版本，healthURL = 本机 /api/health（体检用）。
// 返回要升到的新版本号；真正的换新重启在后台独立脚本里做（本函数很快返回）。
func Start(ctx context.Context, current, healthURL string, done func(error)) (newVer string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("找不到当前程序路径：%w", err)
	}
	exe, _ = filepath.EvalSymlinks(exe)

	if err := checkBase(Base()); err != nil {
		return "", err
	}
	// 1. 下载 .gz 和 .sha256
	dlCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if _, err := exec.LookPath("rc-service"); err != nil {
		if _, err := exec.LookPath("systemctl"); err != nil {
			return "", fmt.Errorf("未找到 OpenRC 或 systemd，请使用手动升级")
		}
	}
	target, err := Latest(dlCtx)
	if err != nil {
		return "", err
	}
	// 升级包大，网络时好时坏时可能下一半断掉：最多试 3 次
	var gz []byte
	for try := 1; ; try++ {
		gz, err = httpGet(dlCtx, Base()+"/"+gzPath)
		if err == nil || try >= 3 || dlCtx.Err() != nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return "", err
	}
	shaRaw, err := httpGet(dlCtx, Base()+"/"+shaPath)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(shaRaw))
	if len(f) == 0 || len(f[0]) != 64 {
		return "", fmt.Errorf("校验文件格式不对（%s），没升级", shaPath)
	}
	want := strings.ToLower(f[0])
	sum := sha256.Sum256(gz)
	if got := hex.EncodeToString(sum[:]); got != want {
		return "", fmt.Errorf("下载的程序校验不过（SHA256 对不上，可能没下全），没升级")
	}
	if SigningEnabled() {
		sig, err := httpGet(dlCtx, Base()+"/"+sigPath)
		if err != nil {
			return "", fmt.Errorf("下载升级包签名失败（这个管家要求升级包带签名）：%w", err)
		}
		if err := Verify(gz, sig); err != nil {
			return "", err
		}
	}

	// 2. 解压成 <exe>.new
	newBin := exe + ".new"
	if err := gunzipTo(gz, newBin); err != nil {
		return "", err
	}
	if err := os.Chmod(newBin, 0o755); err != nil {
		_ = os.Remove(newBin)
		return "", err
	}
	// 3. 跑一下 -version 确认能运行（架构对、没下坏）
	out, err := exec.CommandContext(dlCtx, newBin, "-version").Output()
	if err != nil {
		_ = os.Remove(newBin)
		return "", fmt.Errorf("新程序跑不起来（架构不对或没下全），没升级：%w", err)
	}
	newVer = strings.TrimSpace(string(out))
	if newVer != target {
		_ = os.Remove(newBin)
		return "", fmt.Errorf("包内版本 %q 与发布版本 %q 不一致，请稍后重试", newVer, target)
	}
	if newVer == current {
		_ = os.Remove(newBin)
		return "", fmt.Errorf("已是最新版本（%s）", current)
	}

	// 4. 后台脚本去换新重启（脱离管家进程）
	if err := spawnSwap(exe, newBin, healthURL, newVer, done); err != nil {
		_ = os.Remove(newBin)
		return "", err
	}
	return newVer, nil
}

// gunzipTo 把 gz 内容解压写到 path。
func gunzipTo(gz []byte, path string) error {
	zr, err := gzip.NewReader(strings.NewReader(string(gz)))
	if err != nil {
		return fmt.Errorf("解压失败：%w", err)
	}
	defer zr.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(zr, 500<<20)); err != nil {
		f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("解压写入失败：%w", err)
	}
	return f.Close()
}

// swapScript 换新重启脚本：备份→换新→重启服务（自动认 OpenRC/systemd）→体检→起不来换回旧的。
// 参数：$1=当前程序 $2=新程序 $3=健康检查地址 $4=日志文件 $5=原进程 $6=目标版本。
const swapScript = `#!/bin/sh
set -u
EXE="$1"; NEW="$2"; HEALTH="$3"; LOG="$4"; OLD_PID="$5"; TARGET="$6"
exec >"$LOG" 2>&1
echo "[升级] $(date '+%F %T') 开始 $OLD_PID -> $TARGET"
sleep 1
cp -f "$EXE" "$EXE.prev" || { echo "[升级] 备份失败"; exit 1; }
mv -f "$NEW" "$EXE" || { echo "[升级] 换新失败"; exit 1; }
if command -v rc-service >/dev/null 2>&1; then manager=openrc
elif command -v systemctl >/dev/null 2>&1; then manager=systemd
else echo "[升级] 不支持当前服务管理器"; mv -f "$EXE.prev" "$EXE"; exit 1; fi
restart() {
  case "$manager" in
    openrc) timeout 90 rc-service prism-phone-agent restart ;;
    systemd) timeout 90 systemctl restart prism-phone-agent ;;
  esac
}
# Verify the executable inode as well as the HTTP response. Older agents
# may not expose build identifiers on the unauthenticated health endpoint.
live_binary() {
  [ ! -e "/proc/$OLD_PID/exe" ] || return 1
  for proc in /proc/[0-9]*/exe; do
    if [ "$proc" -ef "$EXE" ]; then return 0; fi
  done
  return 1
}
ready() {
  i=0
  while [ "$i" -lt 40 ]; do
    i=$((i+1)); sleep 1
    code=$(curl -s -m3 -o /dev/null -w '%{http_code}' "$HEALTH" 2>/dev/null || echo 000)
    if [ "$code" = 200 ] && live_binary; then return 0; fi
  done
  return 1
}
if restart && ready && [ "$(timeout 10 "$EXE" -version)" = "$TARGET" ]; then
  echo "[升级] 新进程已就绪 $TARGET"
  exit 0
fi
echo "[升级] 新进程未通过验证，回退"
mv -f "$EXE.prev" "$EXE" || { echo "[升级] 回退文件失败"; exit 2; }
if restart && ready; then
  echo "[升级] 已回退"
  exit 1
fi
echo "[升级] 回退未确认，需人工检查"
exit 2
`

// spawnSwap 写出换新脚本，脱离当前进程在后台跑。
func spawnSwap(exe, newBin, healthURL, target string, done func(error)) error {
	// 脚本放进新建的私有目录（0700），不用 /tmp 下的固定文件名：
	// 否则本机别的用户可以先建好同名文件 / 软链接，改掉 root 要执行的脚本。
	dir, err := os.MkdirTemp("", "pp-upgrade-")
	if err != nil {
		return err
	}
	script := filepath.Join(dir, "pp-upgrade.sh")
	if err := os.WriteFile(script, []byte(swapScript), 0o700); err != nil {
		return err
	}
	// 日志放在程序旁边（root 的目录），升级失败看这里
	log := exe + ".upgrade.log"
	cmd := exec.Command("/bin/sh", script, exe, newBin, healthURL, log, strconv.Itoa(os.Getpid()), target)
	cmd.SysProcAttr = detach()
	// 不接管家的 stdin/stdout，自己写日志文件
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	// The detached script survives restart. If this process stays alive it
	// must reap the child and return the maintenance lease on every exit.
	go func() {
		err := cmd.Wait()
		_ = os.Remove(script)
		_ = os.Remove(dir)
		done(err)
	}()
	return nil
}

// HealthURL 从监听地址推出本机 /api/health 地址（0.0.0.0 / :port 都换成 127.0.0.1）。
func HealthURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil { // 格式不对，兜底
		return "http://127.0.0.1:8099/api/health"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/api/health"
}

// checkBase 下载地址必须是 https（本机地址除外）：http 能被中间人换包，而新程序会以 root 运行。
func checkBase(base string) error {
	u, err := url.Parse(base)
	if err != nil {
		return fmt.Errorf("升级地址不对：%w", err)
	}
	if u.Scheme == "https" {
		return nil
	}
	if h := u.Hostname(); u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost" || h == "::1") {
		return nil
	}
	return fmt.Errorf("升级地址必须是 https（现在是 %s），没升级", base)
}
