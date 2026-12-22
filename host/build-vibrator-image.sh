#!/usr/bin/env bash
# 给 Redroid 镜像加「振动马达」HAL，产出 <原镜像>-vib。
#
# 背景（外设补漏，2026-12-08）：底座 redroid 镜像里只有框架层的 VibratorManagerService（任何安卓都有），
# 但【没有】背后的振动 HAL——lshal 查不到 android.hardware.vibrator、/vendor/bin/hw 没有振动服务、
# vintf 也没声明。结果 isVibratorControllerRegistered=false、Vibrator.hasVibrator() 返回 false，
# 而真机一定有振动器，这是个破绽（App 一查就知道没马达）。A14/A15/A16 实测都缺。
#
# 做法（和摄像头 add-camera.sh、NFC build-nfc-image.sh 一个套路）：从谷歌安卓模拟器的 vendor 里扒
# 现成的 AOSP 参考振动 HAL（android.hardware.vibrator-service.example，纯软件实现，hasVibrator=true、
# on/off/perform/compose 都应答，同时注册 IVibrator/default 和 IVibratorManager/default），层叠进镜像、
# 开机自动起。云手机没有真马达，所以是「有一块能应答的振动芯片」，不会真的震——和真机行为一致（App 调
# vibrate() 成功、不报错、hasVibrator()=true）。
#
# ★SELinux 标签（照 NFC/摄像头）：Docker COPY 进来的文件在镜像层里没有 security.selinux xattr，手机开
#   强制模式时 init 读不了 .rc、hwservicemanager 读不了 vintf → HAL 起不来。所以 COPY 完必须在加载了
#   这台镜像策略的临时容器里用 setfiles 按镜像自己的 file_contexts 给新层打标签。镜像的 file_contexts
#   没给我们这个服务路径配 hal_vibrator_default_exec（redroid 本来不带这服务）→ 先往 vendor_file_contexts
#   补一条，再打标签；.rc 里也直接写死 seclabel u:r:hal_vibrator_default:s0（双保险，域在 AOSP 策略里本就有）。
#
# 用法（root，ARM64 宿主机，装好 docker + debugfs + readelf；板子上都有）：
#   bash host/build-vibrator-image.sh prism-redroid-mali:15-gms-wifi-tel-apps        # → …-vib
#   bash host/build-vibrator-image.sh prism-redroid-mali:16-gms-wifi-tel-apps 16     # 第二参=安卓版本（默认从镜像名猜）
#
# 产出镜像带标签 prism.vibrator=1。管家不用改（init 自己起、框架自己发现），新建/重启该镜像的手机自动带。
set -euo pipefail
log() { printf '[vib] %s\n' "$*"; }
die() { printf '[vib] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker  >/dev/null || die "缺 docker"
command -v debugfs >/dev/null || die "缺 debugfs（apt-get install -y e2fsprogs）"
command -v readelf >/dev/null || die "缺 readelf（apt-get install -y binutils）"

base=${1:?用法：build-vibrator-image.sh <镜像> [安卓版本]}
ver=${2:-$(echo "$base" | grep -oE ':[0-9]+' | head -1 | tr -d ':')}
case "$ver" in 14) emu=34_r04 ;; 15|16) emu=35_r02 ;; *) die "不认识的安卓版本 '$ver'" ;; esac
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
V="$B/emu$emu/vendor.ext4"
[ -s "$V" ] || die "没有模拟器 vendor：$V（先跑过 host/build-wifi-image.sh 或 add-camera.sh，它们会解出来）"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（打标签要用）"
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"

SVC=/bin/hw/android.hardware.vibrator-service.example
NDK=/lib64/android.hardware.vibrator-V2-ndk.so
XML=/etc/vintf/manifest/android.hardware.vibrator.xml
dump(){ debugfs -R "dump $1 $2" "$V" >/dev/null 2>&1; [ -s "$2" ]; }

W=$(mktemp -d "$B/tmp-vibimg.XXXX"); trap 'rm -rf "$W"' EXIT
ctx="$W/ctx"
mkdir -p "$ctx/vendor/bin/hw" "$ctx/vendor/lib64" "$ctx/vendor/etc/init" "$ctx/vendor/etc/vintf/manifest" "$ctx/vendor/etc/selinux"

log "从模拟器 $emu 扒振动 HAL"
dump "$SVC" "$ctx/vendor/bin/hw/android.hardware.vibrator-service.example" || die "模拟器 $emu 里没有 $SVC"
chmod 755 "$ctx/vendor/bin/hw/android.hardware.vibrator-service.example"
dump "$NDK" "$ctx/vendor/lib64/android.hardware.vibrator-V2-ndk.so" || die "模拟器里没有 $NDK"
chmod 644 "$ctx/vendor/lib64/android.hardware.vibrator-V2-ndk.so"
dump "$XML" "$ctx/vendor/etc/vintf/manifest/android.hardware.vibrator.xml" || die "模拟器里没有振动 vintf"

# .rc：照模拟器原样，但加死 seclabel（域在 AOSP precompiled_sepolicy 本就有，不依赖 exec 标签转换）
cat > "$ctx/vendor/etc/init/vibrator-default.rc" <<'EOF'
service vendor.vibrator-default /vendor/bin/hw/android.hardware.vibrator-service.example
    class hal
    user nobody
    group nobody
    seclabel u:r:hal_vibrator_default:s0
EOF

# 依赖：服务 + V2-ndk 的 NEEDED 里，镜像（vendor / VNDK apex）没有的从模拟器 vendor 补拷
python3 - "$ctx" "$V" "$base" "$ver" "$W" <<'PYEOF'
import os, subprocess, sys
ctx, V, base, ver, W = sys.argv[1:6]
probe = os.path.join(W, "probe")
LLNDK = {"libc.so","libm.so","libdl.so","liblog.so","libbinder_ndk.so","libvndksupport.so","libbase.so","libc++.so"}
cid = subprocess.run(["docker","create",base,"/system/bin/sh"],capture_output=True,text=True).stdout.strip()
def needed(p):
    o = subprocess.run(["readelf","-d",p],capture_output=True,text=True).stdout
    return [l.split("[")[1].split("]")[0] for l in o.splitlines() if "(NEEDED)" in l]
def in_image(lib):
    for d in ("/vendor/lib64", "/system/lib64",
              "/system/apex/com.android.vndk.current/lib64",
              f"/system/apex/com.android.vndk.v{int(ver)+20}/lib64"):
        if subprocess.run(["docker","cp",f"{cid}:{d}/{lib}",probe],capture_output=True).returncode==0:
            os.remove(probe); return True
    return False
todo=[os.path.join(ctx,"vendor/bin/hw/android.hardware.vibrator-service.example"),
      os.path.join(ctx,"vendor/lib64/android.hardware.vibrator-V2-ndk.so")]
seen=set(); copied=[]; missing=[]
while todo:
    p=todo.pop()
    for lib in needed(p):
        if lib in seen or lib in LLNDK: continue
        seen.add(lib)
        if in_image(lib): continue
        dst=os.path.join(ctx,"vendor/lib64",lib)
        subprocess.run(["debugfs","-R",f"dump /lib64/{lib} {dst}",V],capture_output=True)
        if os.path.exists(dst) and os.path.getsize(dst)>0:
            os.chmod(dst,0o644); copied.append(lib); todo.append(dst)
        else:
            if os.path.exists(dst): os.remove(dst)
            missing.append(lib)
subprocess.run(["docker","rm",cid],capture_output=True)
print("[vib] 从模拟器补拷的库：", " ".join(sorted(copied)) or "无")
if missing:
    print("[vib] 镜像和模拟器 vendor 里都没有：", " ".join(sorted(missing))); sys.exit(1)
PYEOF

# 从基础镜像取 vendor_file_contexts，补一条「服务二进制 → hal_vibrator_default_exec」
cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/vendor_file_contexts" "$ctx/vendor/etc/selinux/vendor_file_contexts" >/dev/null || { docker rm "$cid">/dev/null; die "镜像里没有 vendor_file_contexts"; }
docker rm "$cid" >/dev/null
vibfc='/vendor/bin/hw/android\.hardware\.vibrator-service\.example u:object_r:hal_vibrator_default_exec:s0'
grep -qF 'android\.hardware\.vibrator-service\.example u:object_r:hal_vibrator_default_exec' "$ctx/vendor/etc/selinux/vendor_file_contexts" \
  || printf '%s\n' "$vibfc" >> "$ctx/vendor/etc/selinux/vendor_file_contexts"
chmod 644 "$ctx/vendor/etc/selinux/vendor_file_contexts"

out="${base}-vib"
# LABEL 在 COPY 前（COPY 必须最后一层，UpperDir 才指向带 /vendor 文件那层，setfiles 打得到标签）
printf 'FROM %s\nLABEL prism.vibrator=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out（基于 $base）"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# 给新层打 SELinux 标签（照 build-nfc-image.sh）
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid">/dev/null; die "镜像里没有 precompiled_sepolicy"; }
: > "$W/file_contexts"
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" "$W/fc.part" >/dev/null 2>&1 && cat "$W/fc.part" >> "$W/file_contexts" || true
done
rm -f "$W/fc.part"; docker rm "$cid" >/dev/null
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > "$W/layers"
DR=$(docker info -f '{{.DockerRootDir}}')
log "给新层打 SELinux 标签（setfiles）"
# 本机有装好工具的 pp-setfiles:12 就用它，不用每次联网装（踩坑 #281）
tool=debian:12-slim; docker image inspect pp-setfiles:12 >/dev/null 2>&1 && tool=pp-setfiles:12
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" "$tool" bash -ec '
  command -v setfiles >/dev/null && command -v python3 >/dev/null || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
# 校验：服务二进制标成 hal_vibrator_default_exec，.rc / vintf / V2-ndk 都有标签
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
slbl=$(getx "$up/vendor/bin/hw/android.hardware.vibrator-service.example")
rlbl=$(getx "$up/vendor/etc/init/vibrator-default.rc")
vlbl=$(getx "$up/vendor/etc/vintf/manifest/android.hardware.vibrator.xml")
nlbl=$(getx "$up/vendor/lib64/android.hardware.vibrator-V2-ndk.so")
log "标签：svc=$slbl  rc=$rlbl  vintf=$vlbl  V2-ndk=$nlbl"
[ "$slbl" = "u:object_r:hal_vibrator_default_exec:s0" ] || die "服务二进制标签不对（$slbl），期望 hal_vibrator_default_exec"
case "$rlbl" in "<无>"|"") die "vibrator-default.rc 没打上标签" ;; esac
case "$vlbl" in "<无>"|"") die "vintf 片段没打上标签" ;; esac
case "$nlbl" in "<无>"|"") die "V2-ndk.so 没打上标签" ;; esac
log "完成：$out"
echo "$out"
