#!/usr/bin/env bash
# 把「隐蔽喂字接收器」烤进镜像里【原生 AOSP 键盘】(com.android.inputmethod.latin) 的 dex，
# 产出 <base>-ime（LABEL prism.ime=1）。
#
# 为什么这么做（任务 #144）：以前用自定义输入法 PpIme，App 一查「当前默认输入法」就看到一个
# 怪包名 com.android.inputmethod.service/.PpIme，是破绽。改用真·系统键盘当默认，查不出来；
# 喂字口藏进键盘自己的 dex：开机 LatinIME.onCreate 里动态 registerReceiver 注册一个接收器
# （动态注册，不进 manifest，PackageManager 枚举组件看不到），管家发广播它就 commitText/ sendKeyEvent。
#
# 喂字协议（管家 control.go 发）：
#   am broadcast -a com.android.inputmethod.latin.SYNC    --es b64 <base64(utf8)>   # commitText 文字
#   am broadcast -a com.android.inputmethod.latin.SYNCKEY --ei code <keycode>       # sendKeyEvent 按键
#
# 做法（保原包不动、只换主 dex，绝不碰 resources.arsc —— 它 STORED、mmap 加载，重打会崩/对齐错）：
#   1) 从镜像里抠出它自己的 LatinIME.apk（各版本/各变体可能不同，就地处理）。
#   2) 核对原包签名指纹 == AOSP shared key（28bbfe4a…）——原生键盘就是 shared 签的；不是就中止。
#   3) apktool d -r（不解资源，回编不走 aapt，A15/A16 都稳）→ 打补丁（加 SyncReceiver + onCreate 注册）
#      → apktool b → 取出新 classes.dex。
#   4) 把新 dex 换进【原包】(zip -d + zip -X)，resources.arsc 原样不动。
#   5) 用 AOSP shared 私钥（公开，android.googlesource.com 下，指纹核对）v1+v2+v3 重签 → 证书和原包一致。
#   6) docker build FROM 镜像 COPY 回原路径 → <base>-ime。
#   7) ★SELinux：Docker COPY 的文件没标签，强制模式下 ART 读不了 apk → 键盘加载资源失败崩溃死循环
#      （踩坑 #183/#258）。COPY 完用 setfiles 按镜像自己的 file_contexts 给新层打标签，校验命中 system_file。
#
# 用法（root，ARM64 宿主机/板子，有 docker + debian:12-slim + java + zip/unzip）：
#   bash host/build-ime-image.sh prism-redroid-mali:16-wifi-tel-apps
#   PP_* 大文件目录约定同其它脚本（板子自动走 /mmc/pp-build）。
set -euo pipefail
log() { printf '[ime] %s\n' "$*"; }
die() { printf '[ime] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
command -v docker >/dev/null || die "缺 docker"
for c in java zip unzip python3; do command -v "$c" >/dev/null || die "缺必需工具 $c"; done

base=${1:?用法：build-ime-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
. "$here/pinned.sh"

B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
mkdir -p "$B"
TOOLS=${PP_TOOLS:-$B/tools}; mkdir -p "$TOOLS"
export TMPDIR="${TMPDIR:-$B/tmp}"; mkdir -p "$TMPDIR"
aptc="$B/kmod/aptcache"; mkdir -p "$aptc"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（setfiles 打标签要用）"

# ---- 工具：apksigner.jar / apktool.jar ----
APKSIGNER_JAR="$TOOLS/apksigner.jar"; [ -f "$APKSIGNER_JAR" ] || APKSIGNER_JAR="$TOOLS/build-tools/34.0.0/lib/apksigner.jar"
[ -f "$APKSIGNER_JAR" ] || die "缺 apksigner.jar（$TOOLS/apksigner.jar）"
APKTOOL_JAR="${PP_APKTOOL:-$TOOLS/apktool.jar}"
if [ ! -f "$APKTOOL_JAR" ]; then
  log "下 apktool 2.10.0"
  curl -fsSL -o "$TOOLS/apktool.jar.part" https://github.com/iBotPeaches/Apktool/releases/download/v2.10.0/apktool_2.10.0.jar \
    && pp_verify "$TOOLS/apktool.jar.part" apktool_2.10.0.jar && mv "$TOOLS/apktool.jar.part" "$TOOLS/apktool.jar" || die "下 apktool 失败"
  APKTOOL_JAR="$TOOLS/apktool.jar"
fi

# ---- AOSP shared 私钥（公开，各安卓版本同一把，指纹核对）----
SHARED_FP=28bbfe4a7b97e74681dc55c2fbb6ccb8d6c74963733f6af6ae74d8c3a6e879fd
if [ ! -f "$TOOLS/shared.pk8" ] || [ ! -f "$TOOLS/shared.x509.pem" ]; then
  log "取 AOSP shared key"
  sb=https://android.googlesource.com/platform/build/+/refs/tags/android-16.0.0_r1/target/product/security
  curl -fsSL "$sb/shared.pk8?format=TEXT"      | base64 -d > "$TOOLS/shared.pk8.part"      || die "取 shared.pk8 失败"
  curl -fsSL "$sb/shared.x509.pem?format=TEXT" | base64 -d > "$TOOLS/shared.x509.pem.part" || die "取 shared.x509.pem 失败"
  mv "$TOOLS/shared.pk8.part" "$TOOLS/shared.pk8"; mv "$TOOLS/shared.x509.pem.part" "$TOOLS/shared.x509.pem"
fi
fp=$(keytool -printcert -file "$TOOLS/shared.x509.pem" 2>/dev/null | grep -i "SHA256:" | tr -d ' :' | tr 'A-F' 'a-f' | sed 's/.*sha256//i')
[ "$fp" = "$SHARED_FP" ] || die "shared key 指纹不对（$fp），不是 AOSP shared，中止"

out="${base}-ime"
W=$(mktemp -d "$B/tmp-ime.XXXX"); trap 'rm -rf "$W"' EXIT
fpof() { java -jar "$APKSIGNER_JAR" verify --print-certs "$1" 2>/dev/null | grep -i "certificate SHA-256" | head -1 | tr -d ' :' | tr 'A-F' 'a-f' | sed 's/.*sha-256digest//i'; }

# ---- 1) 从镜像抠出它自己的 LatinIME.apk ----
cid=$(docker create "$base" /system/bin/sh)
apkpath=$(docker export "$cid" 2>/dev/null | tar -tf - 2>/dev/null | grep -E 'product/app/LatinIME/LatinIME\.apk$' | head -1 || true)
[ -n "$apkpath" ] || { docker rm "$cid" >/dev/null; die "镜像里找不到 .../product/app/LatinIME/LatinIME.apk"; }
docker cp "$cid:/$apkpath" "$W/orig.apk" >/dev/null || { docker rm "$cid" >/dev/null; die "取 LatinIME.apk 失败"; }
docker rm "$cid" >/dev/null
log "原包：/$apkpath （$(wc -c < "$W/orig.apk") 字节）"

# ---- 2) 核对原包是 shared 签 ----
ofp=$(fpof "$W/orig.apk")
[ "$ofp" = "$SHARED_FP" ] || die "原 LatinIME 不是 shared 签（$ofp），本脚本只处理 shared 签的原生键盘"
log "原包签名指纹 = $ofp ✅ (AOSP shared)"

# ---- 3) apktool 解包 → 打补丁 → 回编 → 取新 dex ----
log "apktool d -r（不解资源）"
java -jar "$APKTOOL_JAR" d -r -f -p "$W/aptk" -o "$W/dec" "$W/orig.apk" >/dev/null 2>&1 || die "apktool d 失败"
li=$(find "$W/dec" -path '*com/android/inputmethod/latin/LatinIME.smali' | head -1)
[ -n "$li" ] || die "解包里找不到 LatinIME.smali"
smdir=$(dirname "$li")                      # .../com/android/inputmethod/latin
smroot=$(echo "$li" | sed 's#/com/android/inputmethod/latin/LatinIME.smali$##')  # dec/smali 或 dec/smali_classesN
case "$(basename "$smroot")" in
  smali) dex=classes.dex ;;
  smali_classes*) dex="classes${smroot##*_classes}.dex" ;;
  *) die "LatinIME 所在 smali 目录名怪：$smroot" ;;
esac
log "LatinIME 在 $(basename "$smroot") → 要换的 dex = $dex"

# 3a) 放 SyncReceiver 内部类
cp "$here/ime-latin/SyncReceiver.smali" "$smdir/LatinIME\$SyncReceiver.smali"
# 3b) 追加 ppCmdInstall 方法到 LatinIME.smali 末尾
printf '\n' >> "$li"; cat "$here/ime-latin/ppCmdInstall.smali" >> "$li"
# 3c) 在 onCreate 的 super.onCreate() 之后插一行调用 ppCmdInstall
awk '
  { print }
  /invoke-super \{p0\}, Landroid\/inputmethodservice\/InputMethodService;->onCreate\(\)V/ && !done {
    print "    invoke-static {p0}, Lcom/android/inputmethod/latin/LatinIME;->ppCmdInstall(Lcom/android/inputmethod/latin/LatinIME;)V"
    done=1
  }
' "$li" > "$li.new" && mv "$li.new" "$li"
[ "$(grep -c 'invoke-static {p0}, Lcom/android/inputmethod/latin/LatinIME;->ppCmdInstall' "$li")" = 1 ] \
  || die "onCreate 注入没成功或插多了（没找到 super.onCreate 锚点？）"
log "onCreate 注入 OK（super.onCreate 之后 1 处调用 ppCmdInstall）"

log "apktool b -f（强制全量回编，取新 $dex；-f 跳过变更检测，免得改完立刻回编被当成没变）"
java -jar "$APKTOOL_JAR" b -f -o "$W/rebuilt.apk" "$W/dec" >/dev/null 2>&1 || die "apktool b 失败"
rm -rf "$W/dexx"; mkdir -p "$W/dexx"
unzip -o -j "$W/rebuilt.apk" "$dex" -d "$W/dexx" >/dev/null || die "从回编包取 $dex 失败"
# 用 grep -c 数数（不用 grep -q）：-q 命中即关管道，strings 吃 SIGPIPE，叠加 set -o pipefail 会把成功误判成失败。
[ "$(strings "$W/dexx/$dex" | grep -c SyncReceiver)" -ge 1 ] || die "新 $dex 里没有 SyncReceiver，补丁没进去"

# ---- 4) 把新 dex 换进原包（resources.arsc 原样不动）----
cp -f "$W/orig.apk" "$W/patched.apk"
( cd "$W" && zip -d patched.apk "$dex" >/dev/null )
( cd "$W/dexx" && zip -X "$W/patched.apk" "$dex" >/dev/null )

# ---- 5) shared key 重签 ----
rm -f "$W/signed.apk"
java -jar "$APKSIGNER_JAR" sign --key "$TOOLS/shared.pk8" --cert "$TOOLS/shared.x509.pem" \
  --v1-signing-enabled true --v2-signing-enabled true --v3-signing-enabled true \
  --out "$W/signed.apk" "$W/patched.apk" >/dev/null 2>&1 || die "重签失败"
sfp=$(fpof "$W/signed.apk")
[ "$sfp" = "$SHARED_FP" ] || die "重签后指纹不对（$sfp）"
log "重签 OK，指纹 = $sfp（和原包一致）"

# ---- 6) 打进镜像 ----
mkdir -p "$W/ctx/$(dirname "$apkpath")"
cp "$W/signed.apk" "$W/ctx/$apkpath"
printf 'FROM %s\nLABEL prism.ime=1\nCOPY ctx/ /\n' "$base" > "$W/Dockerfile"
log "构建 $out"
(cd "$W" && docker build -q -t "$out" .) >/dev/null

# ---- 7) setfiles 给新层打 SELinux 标签（照 camfeed 的做法）----
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" "$W/policy" >/dev/null || { docker rm "$cid">/dev/null; die "没有 precompiled_sepolicy"; }
: > "$W/file_contexts"
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" "$W/fc.part" >/dev/null 2>&1 && cat "$W/fc.part" >> "$W/file_contexts" || true
done
rm -f "$W/fc.part"; docker rm "$cid" >/dev/null
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > "$W/layers"
DR=$(docker info -f '{{.DockerRootDir}}')
log "给新层打 SELinux 标签（setfiles）"
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
getx() { python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$1" 2>/dev/null || echo "<无>"; }
lbl=$(getx "$up/$apkpath")
log "标签：LatinIME.apk = $lbl"
case "$lbl" in *system_file*) : ;; *) die "LatinIME.apk 标签不对（$lbl），强制 SELinux 下键盘会崩" ;; esac
log "完成：$out"
echo "$out"
