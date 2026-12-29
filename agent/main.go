// prism-phone-agent：每台 ARM 机器上跑一个，管理这台机器上的安卓容器，并提供管理页。
//
// 配置都从命令行参数来（板子相关的放在 boards/<板子>/agent.env，systemd 服务读它）。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/events"
	"github.com/zhangchedan000/prism-phone/agent/internal/hostguard"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/api"
	"github.com/zhangchedan000/prism-phone/agent/internal/assets"
	"github.com/zhangchedan000/prism-phone/agent/internal/docker"
	netcfg "github.com/zhangchedan000/prism-phone/agent/internal/network"
	"github.com/zhangchedan000/prism-phone/agent/internal/phones"
	"github.com/zhangchedan000/prism-phone/agent/internal/selfcheck"
	"github.com/zhangchedan000/prism-phone/agent/internal/selfupdate"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"github.com/zhangchedan000/prism-phone/agent/internal/timens"
	"github.com/zhangchedan000/prism-phone/agent/internal/wifi"
)

var version = "dev"

func main() {
	// 手机里的命令小助手（踩坑 #135）：pp-timens 加载完手机的 SELinux 规则后拉起，先给挂进来的文件补标签，再等管家的命令
	if len(os.Args) > 2 && os.Args[1] == "pp-cmdd" {
		runCmdServer(os.Args[2])
	}
	// 客户端：管家把「docker exec 手机 命令」换成「管家 pp-cmdc 套接字 [-e K=V]... -- 命令」
	if len(os.Args) > 2 && os.Args[1] == "pp-cmdc" {
		runCmdClient(os.Args[2:])
	}
	// 容器里的启动器模式（开机时长归零，见 timens 包）：不跑管家，建好时间命名空间就 exec 安卓 init。
	if len(os.Args) > 2 && os.Args[1] == "pp-init" {
		if err := prepareContainerInit(); err != nil {
			log.Printf("pp-init：不能启用容器关机，保留原有停止方式：%v", err)
		}
		args := os.Args[2:]
		skipTimens := false
		seMode := ""
		for len(args) > 0 && strings.HasPrefix(args[0], "--") {
			switch {
			case strings.HasPrefix(args[0], "--sensors="):
				startSensors(strings.TrimPrefix(args[0], "--sensors="))
			case args[0] == "--no-timens":
				skipTimens = true
			case strings.HasPrefix(args[0], "--selinux="):
				seMode = strings.TrimPrefix(args[0], "--selinux=")
			}
			args = args[1:]
		}
		if skipTimens {
			timens.Exec(args) // 不建时间命名空间，直接 exec（板子内核 timens 坏时用）
		} else {
			timens.Run(args, seMode)
		}
	}
	// 容器里的传感器喂数据进程（pp-init 开机前起的，见 internal/sensors）
	if os.Getenv("PP_MODE") == "pp-sensors" {
		runSensors()
	}
	listen := flag.String("listen", "127.0.0.1:8099", "监听地址（默认只监听本机，外部访问走 HTTPS 反向代理或 SSH 隧道）")
	mcpListen := flag.String("mcp-listen", "127.0.0.1:8098", "只给 AI 用的口（只有 /mcp，没有管理页和 /api）：外网隧道接这里，服务器上谁连到隧道也进不了管理接口；空 = 不开")
	tlsListen := flag.String("tls-listen", "", "额外的 HTTPS 监听地址（如 0.0.0.0:8443），空=不开。自签证书自动生成缓存在数据目录 tls/。浏览器用视频解码（WebCodecs）必须安全上下文=HTTPS（踩坑 #170）")
	dataDir := flag.String("data", "/opt/prism-phone/data", "数据目录")
	hostID := flag.String("host-id", hostname(), "机器标识")
	hostName := flag.String("host-name", "", "机器显示名")
	gpuFamily := flag.String("gpu-family", "software", "显卡家族：software（无显卡）/ Mali-G610 …")
	gpuMode := flag.String("gpu-mode", "guest", "Redroid gpu_mode：guest（软件渲染）/ host")
	images := flag.String("images", "14=redroid/redroid:14.0.0_64only-latest", "安卓版本=镜像，逗号分隔")
	gappsImages := flag.String("gapps-images", "", "带谷歌服务（GMS）的镜像：安卓版本=镜像，逗号分隔；空 = 这台机器不支持谷歌服务。镜像用 host/build-gapps-image.sh 生成")
	network := flag.String("network", "pp-net", "容器网络名")
	subnet := flag.String("subnet", "10.88.0.0/16", "容器网段")
	memMB := flag.Int64("mem-mb", 3072, "每台容器内存上限（MB）")
	cpus := flag.Float64("cpus", 2, "每台容器 CPU 上限")
	maxRunning := flag.Int("max-running", 4, "同时最多运行几台")
	devHost := flag.Bool("dev-host", false, "开发机：允许「直连（仅开发）」代理")
	noHostGuard := flag.Bool("no-host-guard", false, "不守宿主机内核设置（默认守：手机开机会改宿主机的 kernel.* / vm.*，踩坑 #58）")
	noSensors := flag.Bool("no-sensors", false, "不给手机喂传感器数据（镜像带传感器 HAL 时默认喂，踩坑 #59）")
	noTimens := flag.Bool("no-timens", false, "不让云手机的开机时长归零（出问题时临时关掉用）")
	seMode := flag.String("selinux", "", "手机里开 SELinux（踩坑 #135）：enforcing（强制，像真机）/ permissive（只记录不拦截，调试用）/ 空 = 不开。只对打过标签的镜像（prism.selinux=1，host/image/add-selinux.sh）生效")
	noWifi := flag.Bool("no-wifi", false, "不给手机配虚拟 WiFi（手机照旧用有线 eth0）")
	memOvercommit := flag.Float64("mem-overcommit", 1, "内存超卖倍数：每台手机的内存上限加起来最多是机器可用内存的几倍（板子上设 2.5 左右多开几台；手机里显示的内存不变）")
	memFollow := flag.Bool("mem-follow-model", true, "每台手机的内存上限按机型（例如 8GB）；false 时用固定的 -mem-mb")
	noDataImages := flag.Bool("no-data-images", false, "新手机不用按机型容量的磁盘镜像，/data 直接用宿主机目录")
	dockerSock := flag.String("docker", "/var/run/docker.sock", "Docker socket")
	mihomoAPI := flag.String("mihomo-api", "", "网络模块：mihomo 控制接口地址（例如 127.0.0.1:9090）；空 = 不开网络模块（只适合开发测试）")
	tproxyPort := flag.Int("tproxy-port", 7893, "网络模块：mihomo 透明代理端口")
	redir := flag.Bool("redir", false, "网络模块：用 REDIRECT(NAT) 代替 TPROXY（有的板子 vendor 内核 tproxy 投递不进 mihomo，踩坑 #101；只代理 TCP，UDP 除 DNS 外会被拦）")
	dnsListen := flag.String("dns-listen", "10.88.0.1:1053", "网络模块：mihomo DNS 监听地址（容器网关）")
	outPort := flag.Int("out-port", 7897, "网络模块：管家自己上网（在线升级等）的本地代理端口（只监听 127.0.0.1；先用能用的节点，都不通才直连；0 = 不开）")
	checkPort := flag.Int("check-port", 7899, "网络模块：检测入口端口（只监听 127.0.0.1，用来检测 vless / trojan 等节点；0 = 不开）")
	trashDays := flag.Int("trash-days", 30, "回收站里的旧数据保留几天，超过自动彻底删除（0 = 不自动删）")
	showVersion := flag.Bool("version", false, "显示版本")
	verifyUpdate := flag.String("verify-update", "", "只验升级包签名不启动：-verify-update <升级包.gz> -verify-sig <签名文件>（板子 install.sh 用正在跑的旧管家验新包）")
	verifySig := flag.String("verify-sig", "", "配合 -verify-update：签名文件")
	flag.Parse()
	// 管家用自己专用的 adb 后台程序（端口 5038，钥匙 $HOME/.android/adbkey）。默认 5037 是板子上大家共用的：
	// 谁先用别的钥匙把它启动了（比如测试脚本 multi.sh 用 /mmc/pp-build/adbhome），管家授权进手机的钥匙就对不上，
	// 生活痕迹一直「adb 连不上/没授权」跳过（踩坑 #213）。
	if os.Getenv("ANDROID_ADB_SERVER_PORT") == "" {
		_ = os.Setenv("ANDROID_ADB_SERVER_PORT", "5038")
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *verifyUpdate != "" {
		os.Exit(runVerifyUpdate(*verifyUpdate, *verifySig))
	}
	token := os.Getenv("PP_TOKEN")

	imgs, err := parseImages(*images)
	if err != nil {
		log.Fatalf("参数 -images 不对：%v", err)
	}
	gappsImgs, err := parseImages(*gappsImages)
	if err != nil {
		log.Fatalf("参数 -gapps-images 不对：%v", err)
	}
	profilesFS, err := fs.Sub(assets.FS, "profiles")
	if err != nil {
		log.Fatal(err)
	}
	cat, models, err := phones.LoadProfiles(profilesFS, ".")
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	// 「日志」页：运行日志照旧打到 stderr，同时记进 数据目录/events.log（internal/events）
	if err := events.Default.Open(*dataDir); err != nil {
		log.Printf("日志文件打不开（只记内存）：%v", err)
	}
	events.CaptureStdLog(os.Stderr)
	dc := docker.New(*dockerSock)
	cfg := phones.Config{
		HostID: *hostID, HostName: firstNonEmpty(*hostName, *hostID), GPUFamily: *gpuFamily, GPUMode: *gpuMode,
		Images: imgs, GappsImages: gappsImgs, DataDir: *dataDir, Network: *network, Subnet: *subnet, MemoryMB: *memMB, CPUs: *cpus,
		MaxRunning: *maxRunning, DevHost: *devHost,
	}
	cfg.DataImages = !*noDataImages && phones.DataImagesSupported()
	if tools, err := fs.Sub(assets.FS, "tools"); err == nil {
		cfg.Tools = tools
	}
	cfg.PreallocLoops = os.Geteuid() == 0
	cfg.MemFollowModel = *memFollow
	cfg.MemOvercommit = *memOvercommit
	// 宿主机内核设置：手机开机会改宿主机的 kernel.* / vm.*（踩坑 #58）。先改回来（kernel.modprobe 被清空时下面加载 WiFi 模块也要靠它）
	cfg.HostGuard = !*noHostGuard && os.Geteuid() == 0
	if cfg.HostGuard {
		if err := hostguard.WriteConf(); err != nil {
			log.Printf("写宿主机 sysctl 配置：%v", err)
		}
		hostguard.Fix()
	}
	// 虚拟 WiFi：宿主机准备好了（hwsim、hostapd、dnsmasq……）就开；镜像带不带 WiFi 开机时再看
	if !*noWifi {
		if err := wifi.HostReady(context.Background(), phones.ExecRunner()); err != nil {
			log.Printf("虚拟 WiFi 没开（手机照旧用有线）：%v", err)
		} else {
			cfg.Wifi, cfg.WifiDNS = true, *dnsListen
		}
	}
	cfg.Sensors = !*noSensors
	cfg.Timens = !*noTimens && timens.Supported()
	switch *seMode {
	case "", "enforcing", "permissive":
		cfg.SELinux = *seMode
	default:
		log.Fatalf("-selinux 只能是 enforcing / permissive / 空，不认识 %q", *seMode)
	}
	// pp-init 启动器：喂传感器/RIL + 开机时长归零都靠它，只要其一需要就挂它（Timens 关时 pp-init 仍喂传感器，踩坑 #98）。
	if cfg.Timens || cfg.Sensors {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				cfg.InitHelper = real
			}
		}
	}
	svc := phones.NewService(cfg, dc, st, cat, models)
	svc.WriteBuiltinPreinstalls() // 内置 APK（OAID 服务 com.mdid.msa）写进 preinstall 目录，每台开机自动装
	if status, err := svc.PreparePlayAurora(); err != nil {
		log.Printf("Aurora 商店专用包未就绪：%v", err)
	} else {
		log.Printf("Aurora 商店：%s", status)
	}
	// 本地机型库（导入的机型，<数据目录>/models）；之后导入新的走 POST /api/models/reload
	if b, l := svc.ReloadModels(); l > 0 {
		log.Printf("机型库：内置 %d 款、本地 %d 款", b, l)
	}
	if cfg.PreallocLoops {
		go phones.PreallocLoopDevices()
	}
	if n, err := svc.CleanStaging(); err != nil {
		log.Printf("清理上传临时文件：%v", err)
	} else if n > 0 {
		log.Printf("清掉了 %d 个上次没传完的临时文件", n)
	}
	var net *netcfg.Syncer
	if *mihomoAPI != "" {
		if err := svc.EnsureNetwork(context.Background()); err != nil {
			log.Printf("网络模块：建容器网络失败：%v", err)
		}
		net = &netcfg.Syncer{
			Path: filepath.Join(*dataDir, "mihomo", "config.yaml"),
			Opt:  netcfg.Options{TProxyPort: *tproxyPort, DNSListen: *dnsListen, Subnet: *subnet, DevHost: *devHost, APIListen: *mihomoAPI, CheckPort: *checkPort, OutPort: *outPort, Redir: *redir},
		}
		syncNet := func() {
			if err := net.Sync(context.Background(), st.Snapshot()); err != nil {
				log.Printf("网络模块：%v", err)
			}
		}
		if *outPort > 0 {
			selfupdate.OutProxy = fmt.Sprintf("http://127.0.0.1:%d", *outPort) // 在线升级下载走 pp-out（踩坑 #217）
			netcfg.OutProxy = selfupdate.OutProxy                              // 订阅直连拉不到时也走 pp-out
		}
		syncNet()
		go func() {
			for range time.Tick(3 * time.Second) {
				syncNet()
			}
		}()
		ruleTable := "prism_phone" // host/network.sh apply 加的表（含「其余流量一律丢弃」兜底）
		if *redir {
			ruleTable = "prism_redir" // 板子：/etc/local.d/pp-redir.start 加的表
		}
		svc.SetNetworkGuard(func(id string) error {
			// 规则表不在 = 手机流量不经过代理、直接走机房网络：禁止开机。
			if err := nftTableExists(ruleTable); err != nil {
				return err
			}
			syncNet()
			if err := net.LastError(); err != nil {
				return err
			}
			if why, ok := net.Blocked()[id]; ok {
				return fmt.Errorf("没有网络出口：%s", why)
			}
			return nil
		})
		// 列表页只读现状：后台每 3 秒已经在同步，不用每台每次刷新都再同步一遍
		svc.SetNetworkPeek(func(id string) error {
			if err := net.LastError(); err != nil {
				return err
			}
			if why, ok := net.Blocked()[id]; ok {
				return fmt.Errorf("没有网络出口：%s", why)
			}
			return nil
		})
		svc.SetConnectionCloser(net.CloseConnections)
	} else {
		log.Printf("网络模块没开（-mihomo-api 为空）：云手机直接用宿主机网络，只能用来开发测试")
	}
	check := func() selfcheck.Report { return selfcheck.Run(*dataDir, dc.Ping) }
	rep := check()
	for _, it := range rep.Items {
		mark := "✓"
		if !it.OK {
			mark = "✗ " + it.Fix
		}
		log.Printf("自检 %-10s %s %s", it.Name, it.Info, mark)
	}
	if !rep.OK {
		log.Printf("自检有问题，管理页能打开，但开机可能失败")
	}
	if token == "" && (!localOnly(*listen) || (*tlsListen != "" && !localOnly(*tlsListen))) {
		log.Fatal("监听非本机地址时必须设置 PP_TOKEN（防止别人直接控制你的云手机；-listen 和 -tls-listen 都算）")
	}

	webFS, err := fs.Sub(assets.FS, "web")
	if err != nil {
		log.Fatal(err)
	}
	go svc.RunUsageSampler(context.Background(), 10*time.Second)
	// 宿主机内核设置每 30 秒检查一次（踩坑 #58）
	if cfg.HostGuard {
		go func() {
			for range time.Tick(30 * time.Second) {
				hostguard.Fix()
			}
		}()
	}
	// 上网健康检查：每 2 分钟从每台运行中的手机试连外网（踩坑 #34 断网一个小时才被发现）
	go svc.RunInternetChecker(context.Background(), 2*time.Minute)
	// 电池漂移：每 3 分钟把每台手机的电量/温度推一小步，别让电池冻在一个固定值（battery.go）
	go svc.RunBatteryDrift(context.Background(), 3*time.Minute)
	// 虚拟定位刷新：每 4 秒给设了定位的手机重推一次位置，保持定位新鲜（location.go）
	go svc.RunLocationRefresh(context.Background(), 4*time.Second)
	var health *netcfg.HealthChecker
	if net != nil {
		// 网络模块的宿主机检查：策略路由被删了 30 秒内自动补回
		health = &netcfg.HealthChecker{Syncer: net}
		go health.Loop(context.Background(), 30*time.Second)
		// 断网自动待机：手机的代理节点连续不通就待机，节点恢复 / 换了能用的代理就自动恢复（phones/netfreeze.go）
		svc.SetNodeProbe(func(ctx context.Context, proxyID string) (ok, sure bool) {
			err := net.NodeDelay(ctx, proxyID)
			if errors.Is(err, netcfg.ErrMihomoDown) || errors.Is(err, netcfg.ErrNodeUnknown) {
				return false, false
			}
			return err == nil, true
		})
		go svc.RunNetFreeze(context.Background())
	}
	if *trashDays > 0 {
		go func() {
			for {
				if n, err := svc.PurgeTrash(time.Duration(*trashDays) * 24 * time.Hour); err != nil {
					log.Printf("清理回收站：%v", err)
				} else if n > 0 {
					log.Printf("回收站：彻底删除了 %d 份超过 %d 天的旧数据", n, *trashDays)
				}
				time.Sleep(6 * time.Hour)
			}
		}()
	}
	apiServer := api.New(svc, st, webFS, token, check)
	// AI 控制专用口令（只能用 /mcp：看、点、打字、开关机、开 App；删不了东西）。至少 16 位，太短就不启用。
	if ai := strings.TrimSpace(os.Getenv("PP_AI_TOKEN")); ai != "" {
		if len(ai) < 16 || ai == token {
			log.Printf("PP_AI_TOKEN 太短（至少 16 位）或和管理口令一样，AI 专用口令没启用")
		} else {
			apiServer.SetAIToken(ai)
			log.Printf("AI 控制入口已开：/mcp（AI 专用口令）")
		}
	}
	apiServer.LoadAISettings() // 管理页「API」页换过钥匙 / 关过 AI 控制，以那里存的为准
	apiServer.SetBuildInfo(version, *listen)
	apiServer.RecoverRegression() // 在线升级要用：当前版本号 + 本机监听地址
	if net != nil && net.CanCheck() {
		apiServer.SetNetworkCheck(net.Check)
	}
	svc.SetProxyChecker(func(ctx context.Context, id string) error {
		result, err := apiServer.RunProxyCheck(ctx, id)
		if err == nil && result.TimedOut {
			return context.DeadlineExceeded
		}
		return err
	})
	// 代理状态自动保鲜：失效的 20 分钟重试一次（看恢复没）、能用的 6 小时刷一次，限量限并发（api.RunProxyRecheck）
	go apiServer.RunProxyRecheck(context.Background(), 3*time.Minute)
	// 订阅自动更新：开机 2 分钟后先拉一次，之后每 6 小时；机场换了服务器 IP 按节点名原地改地址（踩坑 #215）
	go apiServer.RunSubscriptionRefresh(context.Background(), 2*time.Minute, 6*time.Hour)
	// 管家重启时正在开机的手机：开机后设置 / 伪造文件会被中断，这里补做（踩坑 #45）
	go svc.WatchReboots(context.Background())
	if n := svc.ResumeRunning(context.Background()); n > 0 {
		log.Printf("补做 %d 台运行中手机的开机后设置", n)
	}
	if health != nil {
		apiServer.SetNetworkHealth(func() any {
			if l := health.Last(); l != nil {
				return l
			}
			return nil
		})
	}
	srv := &http.Server{Addr: *listen, Handler: apiServer.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("prism-phone-agent %s 监听 %s（机器 %s，显卡 %s，机型 %d 个）", version, *listen, cfg.HostName, cfg.GPUFamily, len(models))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	if *mcpListen != "" {
		ms := &http.Server{Addr: *mcpListen, Handler: apiServer.MCPHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Printf("AI 专用口监听 %s（只有 /mcp，外网隧道接这里）", *mcpListen)
			if err := ms.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("AI 专用口 %s 开不了：%v（外网 AI 入口会不通）", *mcpListen, err)
			}
		}()
	}
	// 额外的 HTTPS 口（自签证书）：浏览器的视频解码 WebCodecs 只在「安全上下文」（HTTPS / localhost）才可用，
	// 纯 http 的局域网 IP 不算安全上下文，画面只能退回每秒一张截图（踩坑 #170）。开了 HTTPS 就能播实时视频。
	if *tlsListen != "" {
		startTLS(*tlsListen, *dataDir, apiServer.Handler())
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func parseImages(s string) (map[int]string, error) {
	out := map[int]string{}
	if strings.TrimSpace(s) == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("%q 应该是 版本=镜像", part)
		}
		v, err := strconv.Atoi(kv[0])
		if err != nil {
			return nil, err
		}
		out[v] = kv[1]
	}
	return out, nil
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// nftTableExists 查网络模块的 nft 规则表在不在（开机前的硬性检查）。
func nftTableExists(table string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "nft", "list", "table", "ip", table).CombinedOutput(); err != nil {
		return fmt.Errorf("网络规则表 %s 不在（%s）：流量不会经过代理", table, strings.TrimSpace(firstLine(string(out))))
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// localOnly 监听地址是不是只有本机能连。
func localOnly(addr string) bool {
	return strings.HasPrefix(addr, "127.0.0.1:") || strings.HasPrefix(addr, "localhost:") || strings.HasPrefix(addr, "[::1]:")
}

// runVerifyUpdate 用编进本程序的公钥验升级包签名。返回退出码：0 = 通过（或本程序没启用签名），1 = 不通过。
func runVerifyUpdate(gzPath, sigPath string) int {
	if !selfupdate.SigningEnabled() {
		fmt.Println("这个管家没启用升级签名，不验")
		return 0
	}
	data, err := os.ReadFile(gzPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读签名文件：", err)
		return 1
	}
	if err := selfupdate.Verify(data, sig); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("升级包签名正确")
	return 0
}
