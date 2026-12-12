#!/usr/bin/env bash
# 让瑞芯微硬件编解码服务只用魔云腾 dobox 那一整套配齐的库，产出 <镜像>-c2iso（LABEL prism.c2iso=1）。
#
# 为什么（踩坑 #261）：add-hwcodec.sh 当初只带了「dobox 有、我们 vendor 没有」的库，于是编解码服务一半用 dobox 的库
# （libbinder、libc++、libcodec2*、HIDL 接口库、libstagefright_foundation…），一半用我们自己的
# （libutils、libcutils、libbase、libhidlbase、libui…）。两边是不同人、不同时间编的，平时凑合能跑，
# 开机系统一忙就出怪事：刚 new 出来的对象引用计数是空的、CFI 校验失败，服务反复崩（新机第一次开机最多 6 次）。
# 新做法：不混用。把它依赖的整套库（按 ELF 依赖闭包，dobox vendor 里有的全带上）放进 /vendor/lib64/c2rk/，
# 服务程序和这些库都写上 DT_RUNPATH=/vendor/lib64/c2rk（patchelf），依赖先从这里找——别的 HAL 照旧用我们自己的库，互不影响。
# （试过 rc 里 setenv LD_LIBRARY_PATH：服务换 SELinux 域启动是「安全进程」，链接器忽略 LD_* 环境变量，没用。）
# 进程里另外还会有 /system/lib64 的 libutils、libc++ 等：那是 LLNDK 库（libEGL、libnativewindow…）在系统命名空间里
# 带进来的，安卓本来就这样，不算混用。
# 瑞芯微自己的两个库用镜像里现成的（已经 c2.rk → c2.mt 改过名，踩坑 #156）。
#
# 用法（root，板子上）：bash host/image/isolate-hwcodec.sh <已带硬件编解码的镜像> <安卓版本 15|16>
#   dobox vendor 用 add-hwcodec.sh 缓存的 $B/dobox<版本>-vendor（没有就先跑一次 add-hwcodec.sh）。
set -euo pipefail
log() { printf '[c2iso] %s\n' "$*"; }
die() { printf '[c2iso] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
for c in docker python3 readelf md5sum; do command -v "$c" >/dev/null || die "缺必需工具 $c"; done
base=${1:?用法：isolate-hwcodec.sh <镜像> <安卓版本>}; ver=${2:?缺安卓版本}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
DV="$B/dobox$ver-vendor"; [ -d "$DV/lib64" ] || die "没有 $DV（先跑 add-hwcodec.sh 缓存 dobox vendor）"
SVC=bin/hw/android.hardware.media.c2@1.1-service
out="${base}-c2iso"
W=$(mktemp -d "$B/tmp-c2iso.XXXX"); trap 'rm -rf "$W"' EXIT

cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/vendor/$SVC" "$W/svc" >/dev/null 2>&1 || { docker rm "$cid" >/dev/null; die "镜像里没有硬件编解码服务"; }
mkdir -p "$W/rk"; for n in libcodec2_rk_store.so libcodec2_rk_component.so; do docker cp "$cid:/vendor/lib64/$n" "$W/rk/$n" >/dev/null; done
docker rm "$cid" >/dev/null
[ "$(md5sum < "$W/svc")" = "$(md5sum < "$DV/$SVC")" ] || die "镜像里的编解码服务和 $DV 的不是同一个，库会对不上"
docker image inspect -f '{{index .Config.Labels "prism.c2iso"}}' "$base" | grep -q 1 && die "镜像已经隔离过了"

O="$W/ctx/vendor"; mkdir -p "$O/lib64/c2rk" "$O/bin/hw"; cp "$W/svc" "$O/$SVC"; chmod 755 "$O/$SVC"
python3 - "$DV/lib64" "$W/rk" "$W/svc" "$O/lib64/c2rk" <<'PY'
import os, shutil, subprocess, sys
dv, rk, svc, out = sys.argv[1:5]
def needed(p):
    o = subprocess.run(['readelf', '-dW', p], capture_output=True, text=True).stdout
    return [l.split('[')[1].split(']')[0] for l in o.splitlines() if '(NEEDED)' in l]
q = [svc, f'{rk}/libcodec2_rk_store.so', f'{rk}/libcodec2_rk_component.so']   # component 是 store dlopen 的
for n in os.listdir(rk): shutil.copy2(f'{rk}/{n}', f'{out}/{n}')
seen = set(os.listdir(rk))
while q:
    for lib in needed(q.pop()):
        if lib in seen: continue
        seen.add(lib)
        src = f'{dv}/{lib}'
        if not os.path.exists(src): continue          # libc / liblog 等系统库（LLNDK），照常从系统找
        shutil.copy2(src, f'{out}/{lib}'); q.append(src)
print('专用库 %d 个：%s' % (len(os.listdir(out)), ' '.join(sorted(os.listdir(out)))))
PY
chmod 644 "$O"/lib64/c2rk/*
# 写 RUNPATH（patchelf 在 debian 容器里跑，arm64）
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker run --rm --platform linux/arm64 -v "$W:/w" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc patchelf >/dev/null 2>&1; }
  for f in /w/ctx/vendor/bin/hw/* /w/ctx/vendor/lib64/c2rk/*.so; do patchelf --set-rpath /vendor/lib64/c2rk "$f"; done
  readelf -dW /w/ctx/vendor/bin/hw/* | grep -q "RUNPATH.*c2rk"
' || die "patchelf 写 RUNPATH 失败"
printf 'FROM %s\nLABEL prism.c2iso=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
(cd "$W" && docker build -q -t "$out" .) >/dev/null
bash "$here/label-top-layer.sh" "$out" /vendor/lib64/c2rk/libcodec2_rk_store.so vendor_file /vendor/$SVC mediacodec_exec
log "完成：$out"
echo "$out"
