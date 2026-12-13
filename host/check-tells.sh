#!/usr/bin/env bash
# 差异项自检（只读，不改任何东西）：进一台云手机容器，把「一个装在手机里的 App 能看出这不是真手机」的地方逐项列出来。
#
# 用途：开发测试。搞清楚每一项现在是什么状态、能不能现在在这台机器上解决、还是要等有显卡的板子。
# 不是为了骗过谁，只是把容器和真机的差别摸清楚。
#
# 用法（root，在仓库目录里）：
#   bash host/check-tells.sh [手机ID 或 容器名]
#   不给参数就自动挑第一台正在运行的云手机（pp-* 容器）。
#
# 每项前面的标签：
#   [已遮住]  管家程序的 fakefs 已经改了这项的读取结果，验证它有没有生效
#   [现在可做] 纯软件 / 配置问题，这台甲骨文机器上就能改
#   [容器改不了] 实测在容器里没有干净办法（uname、挂载表已改用内核模块 pp_uts / pp_mnt 解决），要改镜像/自己编组件
#   [等板子]  硬件缺的（显卡、摄像头等），和显卡一个性质，要等 RK3588 板子
set -u

# ---------- 选容器 ----------
arg=${1:-}
if [ -n "$arg" ]; then
  case "$arg" in pp-*) C=$arg ;; *) C="pp-$arg" ;; esac
else
  C=$(docker ps --filter "name=^pp-" --format '{{.Names}}' | head -1)
fi
if [ -z "${C:-}" ]; then
  echo "没有正在运行的云手机容器。先在管理页开一台，或者 bash host/check-tells.sh <手机ID>"; exit 1
fi
if ! docker inspect "$C" >/dev/null 2>&1; then echo "找不到容器 $C"; exit 1; fi
if [ "$(docker inspect -f '{{.State.Running}}' "$C")" != true ]; then echo "容器 $C 没在运行，先开机"; exit 1; fi
echo "自检容器：$C"

# ---------- 小工具 ----------
hide=0; nowfix=0; board=0; cant=0
ax()  { docker exec "$C" sh -c "$1" 2>/dev/null; }                 # 在安卓容器里跑（内核/root 域，文件读、getprop 没问题）
gp()  { docker exec "$C" getprop "$1" 2>/dev/null; }
# axd：要访问 servicemanager（binder）的命令——dumpsys / service / pm / settings / am / cmd / logcat——
# 必须在正确的 SELinux 域里跑。docker exec 跑在内核/root 域，enforcing 下连不上 servicemanager
# （dumpsys 全报 "Can't find service"、sensorservice/battery 都量不到），量到的是错的，会误报
# 「没传感器 / 电池读不到 / 没崩溃」（踩坑 #200，同 #198 的 cgroup）。改用管家 pp-cmdc 进安卓域跑。
# 只传「命令本身」，管道/grep 在宿主机侧接（pp-cmdc 跑单条命令、不是 shell 管道）。
# 注意：变量名不能用 PPID —— 那是 bash 内置只读变量，赋值会失败，socket 路径就错了（踩坑 #200）。
PNUM=${C#pp-}
AGENT=$(command -v prism-phone-agent 2>/dev/null)
[ -z "$AGENT" ] && for p in /opt/prism-phone/prism-phone-agent ./agent/bin/prism-phone-agent; do [ -x "$p" ] && AGENT=$p && break; done
DATADIR=$(pgrep -af 'prism-phone-agent' 2>/dev/null | grep -oE '\-data [^ ]+' | head -1 | awk '{print $2}')
[ -z "$DATADIR" ] && DATADIR=/mmc/pp-data
PPC="$DATADIR/phones/$PNUM/ppc/s"
axd() {  # 安卓域跑 binder 相关命令；pp-cmdc 不可用时兜底 docker exec（可能错域、会标注）
  if [ -n "$AGENT" ] && [ -S "$PPC" ]; then "$AGENT" pp-cmdc "$PPC" -- $1 2>/dev/null
  else docker exec "$C" sh -c "$1" 2>/dev/null; fi
}
hid() { echo "  [已遮住]  $*"; hide=$((hide+1)); }
now() { echo "  [现在可做] $*"; nowfix=$((nowfix+1)); }
# [容器改不了]：实测在容器里没有干净办法，要靠拦系统调用（脆弱）或改镜像/容器运行方式，归到镜像/板子阶段
cnt() { echo "  [容器改不了] $*"; cant=$((cant+1)); }
brd() { echo "  [等板子]  $*"; board=$((board+1)); }
info(){ echo "  ·        $*"; }
sect(){ echo; echo "== $*"; }

# ========== 1. fakefs 已经遮住的，验证有没有生效 ==========
sect "1. 已经处理的（验证 fakefs 生效）"
pv=$(ax 'cat /proc/version')
info "/proc/version：$pv"
echo "$pv" | grep -qiE 'oracle|generic|aws' && now "/proc/version 还露着宿主机内核字样，检查 fakefs 是否覆盖这台" || hid "/proc/version 已按机型改写"
cpuhw=$(ax 'grep -m1 Hardware /proc/cpuinfo'); info "cpuinfo Hardware：${cpuhw:-（无此行）}"
midr=$(ax 'cat /sys/devices/system/cpu/cpu0/regs/identification/midr_el1'); info "cpu0 midr_el1：${midr:-读不到}"
[ -n "$midr" ] && hid "CPU 型号寄存器 midr_el1 有值（按机型写的）" || now "midr_el1 读不到，确认 fakefs 挂载"

# ========== 2. 系统 / 容器特征（现在就能在这台机器上处理）==========
sect "2. 系统 / 容器特征"

# ro.hardware：Redroid 容器经常直接写着 redroid，等于明牌
rohw=$(gp ro.hardware); info "ro.hardware = ${rohw:-空}"
echo "$rohw" | grep -qiE 'redroid|ranchu|goldfish|qemu' && now "ro.hardware=$rohw 暴露是容器：用新镜像（host/build-wifi-image.sh 会按机型芯片名放一份显卡驱动）重建后重启手机，管家开机用 androidboot.hardware=<芯片名>（踩坑 #63）" || hid "ro.hardware=$rohw（按机型芯片名）"

# qemu / 模拟器属性
for p in ro.kernel.qemu ro.boot.qemu init.svc.qemu-props ro.kernel.android.qemud; do
  v=$(gp "$p"); [ -n "$v" ] && now "残留模拟器属性 $p=$v，应清掉"
done

# ro.build.fingerprint / 各 product 属性是否自洽
fp=$(gp ro.build.fingerprint); info "ro.build.fingerprint = ${fp:-空}"
brand=$(gp ro.product.brand); model=$(gp ro.product.model); dev=$(gp ro.product.device)
info "brand/model/device = ${brand}/${model}/${dev}"
echo "$fp" | grep -q "$dev" 2>/dev/null || now "fingerprint 里不含 device=$dev，机型属性之间可能不自洽，核对一遍"
bootimg=$(gp ro.bootimage.build.fingerprint); vendfp=$(gp ro.vendor.build.fingerprint)
# 注意：真机各分区指纹本来就不一样（小米 / 联发科的 vendor、odm 指纹停在出厂安卓版本，system 是通用镜像），
# 有真机分区数据（机型档案 buildProps）的机型照搬真机，不一致是对的（踩坑 #52）；这里只列出来看。
info "vendor 指纹：${vendfp:-空}"; info "bootimage 指纹：${bootimg:-空}"
# 全分区扫描：各分区的 fingerprint / build.id / product.name 不能残留 redroid / userdebug / eng.frank
# （system_ext / vendor_dlkm / odm_dlkm / system_dlkm 这些分区容易漏，魔云腾改机 SDK 也处理，2026-11-15 已覆盖）
#
# test-keys 要单独看（踩坑 #199）：真机各分区本就不一样，system_dlkm 装的是 GKI 通用内核模块、
# 很多真机这个分区照搬 AOSP 通用构建、build.tags 就是 test-keys、版本号也比 system 分区旧一代
# （samsung SM-F7660 实测：system=安卓16 BP2A/release-keys，system_dlkm=安卓15 AP3A/test-keys）。
# 有真机档案（主指纹是干净 release-keys）时照搬真机 dump 是对的，不是破绽——改成 release-keys 反而和真机不一样。
# 所以：redroid/userdebug/eng./UD2A（redroid 基础镜像默认值）永远当残留报；单纯 test-keys 只在「没真机档案」时才当残留。
partleak=0
mainfp=$(gp ro.build.fingerprint)
realdump=0
echo "$mainfp" | grep -qiE 'release-keys' && ! echo "$mainfp" | grep -qiE 'redroid|userdebug|generic' && realdump=1
for part in system vendor odm product system_ext vendor_dlkm odm_dlkm system_dlkm bootimage; do
  for attr in build.fingerprint build.id build.tags build.type; do
    v=$(gp "ro.${part}.${attr}")
    if echo "$v" | grep -qiE 'redroid|userdebug|eng\.|UD2A'; then
      now "分区属性 ro.${part}.${attr}=$v 残留默认镜像痕迹，fingerprintProps 应覆盖"; partleak=$((partleak+1))
    elif echo "$v" | grep -qiE 'test-keys'; then
      if [ "$realdump" = 1 ]; then
        info "ro.${part}.${attr}=$v（真机档案里 ${part} 分区就是 test-keys，GKI/dlkm 分区常见，照搬真机、不是破绽，踩坑 #199）"
      else
        now "分区属性 ro.${part}.${attr}=$v 带 test-keys 且这台没真机档案（主指纹不干净），fingerprintProps 应覆盖"; partleak=$((partleak+1))
      fi
    fi
  done
  n=$(gp "ro.product.${part}.name")
  echo "$n" | grep -qiE 'redroid' && { now "ro.product.${part}.name=$n 还是 redroid_arm64_only，应盖成真实产品名"; partleak=$((partleak+1)); }
done
[ "$partleak" = 0 ] && hid "全部 9 个分区的 fingerprint/build/product.name 都已盖干净（无 redroid/userdebug/eng. 残留；真机档案里的 test-keys 是照搬真机）"
# ro.build.description 含空格，启动参数传不了，是已知的镜像阶段残留
desc=$(gp ro.build.description); echo "$desc" | grep -qiE 'redroid|userdebug|test-keys' && brd "ro.build.description=$desc 残留（含空格，启动参数传不了，要镜像阶段改 build.prop；魔云腾 build.prop 剥离层一并处理）"

# 内核：App 直接调 uname() 拿到的是宿主机内核（fakefs 只改文件视图，改不了系统调用）
unamer=$(ax 'uname -r'); info "uname -r（系统调用）：$unamer"
hostk=$(uname -r)
if [ "$unamer" = "$hostk" ]; then
  if [ -e /proc/pp_uts ]; then now "uname -r 还是宿主机内核 $unamer，但 pp_uts 模块装了：这台可能是装模块之前开的，重启手机（踩坑 #64）"
  else now "uname -r 是宿主机内核 $unamer：装内核模块 pp_uts（bash host/build-kmod.sh pp_uts）后重启手机（踩坑 #64）"; fi
else hid "uname -r = $unamer（按机型，宿主机是 $hostk）"; fi

# ro.kernel.version 要和 uname 的大小版本一致（踩坑 #84：原来露宿主机的 6.17）
rkv=$(gp ro.kernel.version); umm=$(echo "$unamer" | grep -oE '^[0-9]+\.[0-9]+')
if [ -n "$rkv" ] && [ -n "$umm" ] && [ "$rkv" != "$umm" ]; then now "ro.kernel.version=$rkv 和 uname($umm) 对不上（踩坑 #84）：更新管家后重启手机"
else hid "ro.kernel.version=$rkv 和 uname 一致"; fi

# ro.bootmode：Redroid 默认 unknown，真机正常开机是 normal（踩坑 #84）
bm=$(gp ro.bootmode); [ "$bm" = unknown ] && now "ro.bootmode=unknown（真机是 normal，踩坑 #84）：更新管家后重启手机" || hid "ro.bootmode=$bm"

# /proc/mounts：overlay、docker、fakefs 自己的 bind mount 都会露
mnt=$(ax 'cat /proc/mounts')
if echo "$mnt" | grep -qiE 'overlay|/opt/prism-phone|lxcfs|mqueue'; then
  if [ -e /proc/pp_mnt ]; then now "/proc/mounts 还有容器痕迹（overlay / 宿主机路径 / lxcfs），但 pp_mnt 模块装了：这台手机可能是装模块之前开的，重启手机再看（踩坑 #68）"
  else now "/proc/mounts 有 overlay + containerd 路径、宿主机路径（容器特征）：装内核模块 pp_mnt（bash host/build-kmod.sh pp_mnt）后重启手机（踩坑 #68）"; fi
else hid "/proc/mounts 没有 overlay / 宿主机路径（pp_mnt 改写生效）"; fi
echo "$mnt" | grep -qiE '/dev/null .* (cpuinfo|midr|version|osrelease)' && info "fakefs 的 bind mount 挂载点本身也在 /proc/mounts 里（遮了内容、露了手法）——同上，遮不住"
bindcnt=$(echo "$mnt" | grep -cE 'cpuinfo|midr_el1|osrelease|/proc/version'); [ "$bindcnt" -gt 0 ] && info "可疑 bind mount 行数：$bindcnt"

# statfs("/") 的文件系统类型号：根目录是 overlay 一看就是容器（踩坑 #80）；pp_mnt 会把它改成 ext4
st=$(ax 'stat -f -c %T /')
case "$st" in
  overlay|*794c7630*) now "statfs(\"/\") 返回 overlay 类型号（容器特征）：装/重载 pp_mnt 内核模块后重启手机（踩坑 #80）" ;;
  "") info "statfs(\"/\") 读不到（容器没在跑？）" ;;
  *) hid "statfs(\"/\") = $st（不是 overlay，pp_mnt statfs 改写生效）" ;;
esac

# /proc/bus/input/devices：QEMU/virtio 虚拟机输入设备（踩坑 #82）
inp=$(ax 'cat /proc/bus/input/devices 2>/dev/null | grep -icE "QEMU|virtio|VMware|VirtualBox|goldfish"')
[ "${inp:-0}" -gt 0 ] && now "/proc/bus/input/devices 有 $inp 行虚拟机输入设备（QEMU/virtio 等）：装/重载 pp_mnt 后重启手机（踩坑 #82）" || hid "/proc/bus/input/devices 没有虚拟机输入设备（pp_mnt 过滤生效）"

# cgroup：容器路径。必须进「安卓 init 的 cgroup 命名空间」读才是 App 视角——redroid 的 init 自己
# unshare 了 cgroup 命名空间，App 都是 init 的子进程、在那个命名空间里，/proc/*/cgroup 显示的是
# cgroup 根相对路径（/），干净。用 docker exec（ax）读是宿主机 cgroup 命名空间，会看到
# /docker/<64位id>，那是测量错觉、不是任何 App 能看到的（踩坑 #198：为此一度想上 cgroupns=private，
# 结果板子是安卓混合 cgroup、有 cpuctl 非标准 v1 控制器，private 下 runc 挂不了它、容器直接起不来）。
cpid0=$(docker inspect -f '{{.State.Pid}}' "$C" 2>/dev/null)
cg=$(nsenter -t "$cpid0" -C cat /proc/1/cgroup 2>/dev/null)
if [ -z "$cg" ]; then info "cgroup：nsenter 读不到（内核不支持？），跳过——别用 docker exec 读，那是宿主机视角会误报（踩坑 #198）"
elif echo "$cg" | grep -qiE 'docker|containerd|/pp-'; then now "/proc/1/cgroup（App 视角）露出 docker/containerd 路径：cgroupns=private 板子起不来，要内核模块过滤（踩坑 #198）"
else hid "/proc/1/cgroup 干净（App 在 init 的 cgroup 命名空间里只看到 / 相对路径；docker exec 读会有 /docker 是宿主机视角、不是 App 视角，踩坑 #198）"; fi

# SELinux：容器里常是 Permissive，真机是 Enforcing
se=$(ax 'getenforce'); info "SELinux：${se:-读不到}"
[ "$se" = Enforcing ] || brd "SELinux=$se（真机是 Enforcing）。状态由宿主机内核决定，这台 Ubuntu 没开 SELinux，容器里改不动——要在有 SELinux 的板子上处理"

# root / 调试开关
dbg=$(gp ro.debuggable); sec=$(gp ro.secure); info "ro.debuggable=$dbg  ro.secure=$sec"
[ "$dbg" = 1 ] && now "ro.debuggable=1（真机出厂是 0）"
[ "$sec" = 0 ] && now "ro.secure=0（真机是 1）"
ax 'command -v su >/dev/null && echo yes' | grep -q yes && now "容器里有 su（root 可见），App 能检测到已 root"
vbs=$(gp ro.boot.verifiedbootstate); info "ro.boot.verifiedbootstate=${vbs:-空}"
[ "$vbs" = green ] || now "verifiedbootstate=${vbs:-空}（真机锁 bootloader 是 green），Play Integrity 之类会看"

# adb 状态
adbp=$(gp service.adb.tcp.port); [ -n "$adbp" ] && info "service.adb.tcp.port=$adbp（内部用，别对外）"

# 网卡：有 WiFi 镜像时手机里只有 lo + wlan0（踩坑 #57），否则是容器的 eth0 / 10.88 内网
ifs=$(ax 'ip -o addr show 2>/dev/null || cat /proc/net/fib_trie 2>/dev/null | head')
if echo "$ifs" | grep -qE '10\.88\.|veth|eth0'; then
  now "网卡是容器虚拟网卡 eth0 / 10.88 内网段，安卓看到的是「以太网」（真机是 WiFi）。换成带 WiFi 的镜像（host/build-wifi-image.sh，agent.env 里指过去）后管家自动配虚拟 WiFi"
elif echo "$ifs" | grep -q wlan0; then
  wst=$(axd 'cmd wifi status' | grep -m1 "connected to")
  [ -n "$wst" ] && hid "手机走 WiFi（只有 wlan0，${wst#*Wifi is }），没有 eth0" || now "有 wlan0 但 WiFi 没连上（看管家日志里的 WiFi 行）"
fi

# 屏幕密度：和机型档案对不对得上（文档里标过待核实）
den=$(ax 'wm density 2>/dev/null' | tr -dc '0-9 :a-zA-Z'); info "wm density：${den:-读不到}"
info "↑ 和该机型官方 dpi 核对（进度记录里标了 dpi 待真机核实）"

# ========== 2b. 2026-11-16 ADB 体检修掉的项（防复发，踩坑 #44–#49）==========
sect "2b. 开机后处理（防复发）"
ax 'ls /.dockerenv' | grep -q dockerenv && now "/.dockerenv 还在（开机后 removeTraces 应删掉）" || hid "/.dockerenv 已删"
ax 'ls /pp-init' | grep -q pp-init && now "根目录还有 /pp-init（应已搬进 /data）" || hid "/pp-init 不在根目录（启动器已搬 /data，App 看不到）"
ax 'ls -ad /.ppfake /.pplxcfs 2>/dev/null' | grep -qE '\.ppfake|\.pplxcfs' && now "根目录残留 /.ppfake 或 /.pplxcfs 挂载点（应搬到 /data 下，App 看不到）" || hid "伪造/LXCFS 挂载点不在根目录（已在 /data 下）"
axd 'pm list packages org.chromium.webview_shell' | grep -q webview_shell && now "AOSP 测试 App org.chromium.webview_shell 还在（开机设置应卸掉）" || hid "AOSP 测试 App webview_shell 已卸"
ch=$(gp ro.build.characteristics); [ "$ch" = default ] && now "ro.build.characteristics=default（模拟器默认值）" || hid "ro.build.characteristics=$ch"
for p in dalvik.vm.isa.arm64.variant ro.bionic.cpu_variant; do
  v=$(gp "$p"); [ "$v" = generic ] && now "$p=generic（通用编译，真机写具体核心）" || info "$p=${v:-空}"
done
fps=$(axd 'dumpsys SurfaceFlinger' | grep -m1 refresh-rate | grep -oE '[0-9]+\.[0-9]+'); info "屏幕刷新率：${fps:-读不到} Hz"
[ -n "$fps" ] && awk "BEGIN{exit !($fps < 50)}" && now "刷新率只有 $fps Hz（redroid_fps 超过 120 会变 15Hz，见踩坑 #44）"
parts=$(ax 'grep "CPU part" /proc/cpuinfo | sort -u | wc -l'); info "cpuinfo 里不同核心类型数：${parts:-?}"
[ "${parts:-0}" = 1 ] && info "↑ 只有一种核心：宿主机核少时 fitCPUs 应按比例保留大核（8 核机型应看到 2 种以上）"
cpid=$(docker inspect -f '{{.State.Pid}}' "$C")
if [ "$(readlink /proc/$cpid/ns/time 2>/dev/null)" != "$(readlink /proc/self/ns/time)" ]; then hid "安卓在自己的时间命名空间里（开机时长从 0 开始；注意 docker exec 读 /proc/uptime 仍是宿主机值，要用 adb shell 看）"
else now "安卓和宿主机共用时钟：uptime 显示宿主机开了多久（管家 -no-timens？内核不支持 CONFIG_TIME_NS？见踩坑 #49）"; fi
bpres=$(axd 'dumpsys battery' | grep -m1 'present:' | awk '{print $2}'); [ "$bpres" = false ] && now "电池 present=false（真机永远 true，开机设置应设 present 1）" || info "电池 present=${bpres:-?}"
adbon=$(axd 'settings get global adb_enabled'); [ "$adbon" = 1 ] && info "USB 调试开着（adb_enabled=1，App 能读到）：这台在管理页打开了 ADB；平时用完关掉" || hid "USB 调试关着（adb_enabled=${adbon:-?}）"
desc=$(gp ro.build.description); echo "$desc" | grep -qiE 'redroid|userdebug|test-keys' || hid "ro.build.description 已是真机格式：$desc"
pb=$(docker exec -u 10100 "$C" sh -c 'cat /product/etc/build.prop /system_ext/etc/build.prop' 2>/dev/null | grep -ciE 'redroid|userdebug|test-keys')
[ "${pb:-0}" -gt 0 ] && now "App 能直接读的 /product、/system_ext 的 build.prop 里还有 $pb 行 redroid / userdebug / test-keys（开机应按最终身份改写，踩坑 #55）" || hid "App 能读的 build.prop 文件里没有 redroid 痕迹"
bton=$(axd 'settings get global bluetooth_on')
if [ "$bton" = 1 ]; then
  if systemctl is-active "ppbt-${C#pp-}" >/dev/null 2>&1; then
    hid "bluetooth_on=1，但这台有模拟蓝牙芯片在跑（rootcanal/ppbt active），蓝牙可用——正常，不是破绽"
  elif axd 'ps -A' | grep -qE 'bluetooth-service|com\.android\.bluetooth'; then
    # 有的镜像蓝牙走安卓里的 vendor HAL（build-wifi-image.sh 的蓝牙段），不是宿主机 ppbt 单元：
    # HAL / 蓝牙 App 进程在跑、没崩就是正常（崩的话上面「本次开机崩溃」会报出来）
    hid "bluetooth_on=1，蓝牙 HAL / 进程在安卓里正常跑（没崩）——正常，不是破绽"
  else
    now "bluetooth_on=1 但没有蓝牙芯片 / HAL 在跑：开机蓝牙进程会连崩（踩坑 #48）"
  fi
else
  info "bluetooth_on=${bton:-?}"
fi
crashlog=$(axd 'logcat -b crash -d')
crash=$(echo "$crashlog" | grep -cE 'Fatal signal|FATAL EXCEPTION')
[ "${crash:-0}" -gt 0 ] && { now "这次开机有 $crash 次崩溃（下面是崩的进程）"; echo "$crashlog" | grep -oE 'Process: [a-z0-9._:]+|pid [0-9]+ \([^)]*\)' | sort | uniq -c | sort -rn | head -5 | sed 's/^/             /'; } || hid "这次开机没有崩溃"

# ========== 3. 硬件缺的（和显卡一个性质，等板子）==========
sect "3. 硬件缺失（等板子，和显卡同类）"

# 显卡 / 渲染器
rend=$(axd 'dumpsys SurfaceFlinger' | grep -iE "GLES|renderer" | head -1)
info "渲染器：${rend:-读不到}"
echo "$rend" | grep -qiE 'swiftshader|software|llvmpipe|android emulator' && brd "GPU 是软件渲染（SwiftShader）——最大差异项，等板子上真 Mali 解决" || info "渲染器未见软件渲染字样（到板子上再确认是硬件 Mali）"
ls_dri=$(ax 'ls /dev/dri 2>/dev/null'); [ -z "$ls_dri" ] && brd "没有 /dev/dri（没有 GPU 设备节点）" || info "/dev/dri：$ls_dri"

# 传感器（踩坑 #59：模拟器 HAL + 管家喂数据）
senslog=$(axd 'dumpsys sensorservice')
hw=$(echo "$senslog" | grep -oE "Total [0-9]+ h/w sensors" | grep -oE "[0-9]+")
if [ "${hw:-0}" -ge 1 ]; then
  hid "有 $hw 个硬件传感器（加速度 / 陀螺仪 / 磁力计 / 距离 / 光线等）"
  echo "$senslog" | grep -qiE "goldfish|Android Open Source Project" && now "传感器名字 / 厂商还带模拟器字样（镜像没用 patch-ranchu.py 重建）"
  # dump 里这行带芯片名前缀（如「LSM6DSVTR Accelerometer: last 50 events」），不能用 ^ 锚定；
  # 事件数据在下一行（ts=.../wall=... x, y, z）。名字中间可能还夹「Non-wakeup」（lsm6dso Accelerometer Non-wakeup: last 50 events），
  # 所以冒号前允许别的字（12-13 误报 5/8 台）。
  ev=$(echo "$senslog" | grep -A1 -E "Accelerometer[^:]*: last" | grep -E "ts=|wall=" | head -1 | sed 's/^[[:space:]]*//')
  [ -n "$ev" ] && info "加速度最近一条：$ev" || now "加速度计没有数据（看手机里 vendor.sensord 进程在不在）"
  info "传感器名字、量程是通用值（各机型真实芯片名要真机数据）"
else
  now "没有传感器（换带传感器的镜像：host/build-wifi-image.sh 重建，标签 prism.sensors=1）"
fi

# 摄像头
# A15/A16 的 dump 是「Number of camera devices: 2」，老写法只认「Camera 0 / device id」→ 误报没摄像头（12-13）
cam=$(axd 'dumpsys media.camera' | grep -oiE "Number of camera devices: [0-9]+" | grep -oE "[0-9]+$")
[ -n "$cam" ] || cam=$(axd 'dumpsys media.camera' | grep -ciE "Camera [0-9]|device id")
[ "${cam:-0}" -ge 1 ] && info "摄像头条目：$cam" || brd "没有摄像头（模拟器的摄像头服务依赖模拟器显存，云上编不了真的，踩坑 #66）"

# 电话 / SIM / IMEI
simop=$(gp gsm.sim.operator.alpha); brd_sim=$(gp gsm.operator.alpha); simstate=$(gp gsm.sim.state)
tel=$(axd 'pm list features' | grep -c "android.hardware.telephony")
rild=$(gp init.svc.vendor.ril-daemon)
if [ -n "$simop$brd_sim" ] || [ "$simstate" = LOADED ] || [ "$simstate" = READY ]; then hid "SIM 已加载：运营商 ${simop:-$brd_sim}（state=${simstate:-?}）"
elif [ "$rild" = running ]; then info "SIM 还在加载（rild 在跑、state=${simstate:-空}）——SIM 在开机后 10~30 秒才就绪；这是开机早期查的，稍等再跑一次（踩坑 #65，不是破绽）"
elif [ "${tel:-0}" -ge 1 ]; then now "有电话子系统但 rild 没在跑、SIM 没加载：检查镜像 rild（prism.ril 标签 / host/build-wifi-image.sh，踩坑 #65）"
else now "没有电话子系统（ro.radio.noril=yes，真机即便无卡也有）：换新镜像（host/build-wifi-image.sh，踩坑 #65）"; fi

# 蓝牙
axd 'dumpsys bluetooth_manager' | grep -qi "enabled\|address" && info "有蓝牙子系统" || cnt "蓝牙开不了：Redroid 自带的蓝牙 HAL（rootcanal）编译产物有问题，原版也崩（踩坑 #48）；要自己编 rootcanal + HAL。现在蓝牙保持关闭（真机常见状态）"

# 电池：已由管家的电池漂移处理（随机 60% 放电/40% 充电，插口+status 一致，后台慢漂）。
# 这里只做提示：显示 AC 本身不是差异项（真机充电时也是 AC）；真正的差异项是"永远 AC、电量不动"。
batt=$(axd 'dumpsys battery')
bl=$(echo "$batt" | grep -iE 'level|AC powered|status' | tr '\n' ' '); info "电池：${bl:-读不到}"
if echo "$batt" | grep -qi 'AC powered: true'; then
  info "↑ 这台当前是充电态（AC）。注：电池漂移已实现（battery.go），放电态会显示 false；若所有手机永远 AC 才是问题"
else
  hid "电池为放电态（AC=false），电池漂移已生效"
fi

# ========== 2026-11-17 App 视角全面体检补的项（踩坑 #73~#79） ==========
sect "App 视角补充（#73~#79）"
# DNS：fake-ip 的 198.18 段
dnsr=$(ax 'ping -c1 -W2 www.google.com 2>&1 | head -1' | grep -oE '\([0-9.]+\)' | head -1 | tr -d '()')
case "$dnsr" in 198.18.*|198.19.*) now "域名解析出 Clash 假地址 $dnsr（App 一看就知道开了代理）：更新管家（网络模块改 redir-host，踩坑 #73）" ;;
  "") info "DNS：ping 不出地址（没网？）" ;; *) hid "域名解析出真实地址（$dnsr）" ;; esac
# /dev 里服务器硬件
hostdev=$(ax 'ls /dev' | grep -cE '^(loop[0-9]+|sd[a-z]+[0-9]*|kvm|vhost-net|vfio|vmci|zfs|vcs|tty[1-9][0-9]*)$')
[ "${hostdev:-0}" -gt 0 ] && now "/dev 里还有 $hostdev 个服务器硬件节点（sda、loop、kvm…）：更新管家后重启手机（踩坑 #74）" || hid "/dev 里没有服务器硬件节点"
# 模拟器字样的文件名
emu=$(ax 'ls /vendor/bin /vendor/bin/hw /vendor/lib64 /vendor/lib64/hw /vendor/etc/init /dev 2>/dev/null' | grep -ciE 'goldfish|cuttlefish|ranchu|redroid|qemu')
[ "${emu:-0}" -gt 0 ] && now "/vendor、/dev 里还有 $emu 个带模拟器代号的文件名：用新镜像（prism.names=1）重启手机（踩坑 #75）" || hid "/vendor、/dev 文件名没有模拟器代号"
# 无线网卡名
phy=$(ax 'cat /sys/class/net/wlan0/phy80211/name 2>/dev/null')
case "$phy" in "") ;; phy[0-9]*) hid "无线网卡名 $phy" ;; *) now "无线网卡名 $phy（真机是 phyN）：这内核不许把 wiphy 改名成 phy%d，正确改法要动 WiFi 关机清理、有网卡泄漏风险，暂缓到板子上能反复开关机测时再做（踩坑 #76）" ;; esac
# /proc/net 里自己的端口、Docker DNS
lst=$(ax 'cat /proc/net/tcp /proc/net/tcp6 /proc/net/udp 2>/dev/null' | awk '{print $2}' | grep -ciE ':(1901|1902|1903|1904|2580)$|^0B00007F:')
[ "${lst:-0}" -gt 0 ] && now "/proc/net 里能看到 $lst 个自己的监听端口 / Docker DNS（127.0.0.11）：装 pp_mnt 后重启手机（踩坑 #77）" || hid "/proc/net 里看不到自己的端口和 Docker DNS"
# 电池类型
tech=$(axd 'dumpsys battery' | sed -n 's/^ *technology: *//p' | head -1)
[ -z "$tech" ] && now "电池类型是空的（真机 Li-ion / Li-poly）：更新管家后重启手机（踩坑 #78）" || hid "电池类型 $tech"
# 分区属性里的 generic
gen=$(ax 'getprop' | grep -E '^\[ro\.(product\.[a-z_]+\.device|bionic\.2nd_cpu_variant|bionic\.cpu_variant)\]: \[generic\]' | head -3 | tr '\n' ' ')
[ -n "$gen" ] && now "属性里还有 generic：$gen" || hid "分区设备名、CPU 类型属性没有 generic"
# boot_id（单台看不出重复，多台互查在 check-link.sh）
info "boot_id：$(ax 'cat /proc/sys/kernel/random/boot_id')（多台手机互查用 bash host/check-link.sh，踩坑 #79）"
# eMMC CID / serial（硬件 ID，-r--r--r-- App 不要权限就能读）：所有云手机共用一块板子 eMMC，
# 不伪造就全一样→多台被关联（踩坑 #197）。管家按手机 id 每台伪造，这里和板子真值比：一样=没盖住。
cid=$(ax 'cat /sys/block/mmcblk0/device/cid 2>/dev/null')
boardcid=$(cat /sys/block/mmcblk0/device/cid 2>/dev/null)
if [ -z "$cid" ]; then info "读不到 /sys/block/mmcblk0/device/cid（这镜像可能没这节点）"
elif [ -n "$boardcid" ] && [ "$cid" = "$boardcid" ]; then now "eMMC CID=$cid 和板子真值一样（多台会被这固定硬件 ID 关联）：更新管家后重启手机（踩坑 #197）"
else hid "eMMC CID 已按台伪造（$cid，和板子真值不同；多台互查用 bash host/check-link.sh）"; fi
# 服务器内核模块（板子阶段）
vm=$(ax 'ls /sys/module' | grep -cE '^(xen|kvm|virtio_|vmw_|mac80211_hwsim)')
[ "${vm:-0}" -gt 0 ] && cnt "/sys/module 里能看到 $vm 个服务器 / 虚拟机的内核模块（xen、kvm、virtio、hwsim）：要改内核，板子不是虚拟机，大部分自然没有"

# ========== 小结 ==========
sect "小结"
echo "  已遮住 $hide 项 · 现在可做 $nowfix 项 · 容器改不了 $cant 项 · 等板子 $board 项"
echo
echo "  · [现在可做] 的项，这台甲骨文机器上就能一项项改。"
echo "  · [容器改不了] 的项，容器里没有干净办法，要改镜像 / 自己编组件（uname、挂载表已用内核模块解决）。"
echo "  · [等板子] 的项都是硬件缺的，和显卡一个性质，RK3588 板子到手插上真硬件后再处理，现在做了也白做。"
echo "  · 这个脚本只读不改，可以随时跑。"
