#!/bin/sh
# 给镜像里「没带预编译文件（oat）」的系统应用补上预编译结果，省掉新手机第一次开机现编译的那 30 多秒（踩坑 #251）。
#
# 背景：谷歌版镜像 /product、/system_ext 里有 17 个谷歌预装 App（GmsCore、Phonesky、VelvetTitan、SpeechServices、
# talkback、Dialer、SetupWizard……）没有 oat/ 目录，每台新手机第一次开机都要在「PMS 就绪 → AMS 就绪」之间把它们
# 现编译一遍（Q1 实测 34 秒，events 里 opt_dialog_num_dexopted=34）。别的 76 个系统应用镜像里本来就带 oat，开机直接跳过。
#
# 做法：拿一台「用这个镜像开过机」的手机，它的 /data/dalvik-cache/arm64 里就是安卓自己（artd，首次开机的 verify 档）
# 编出来的结果。按安卓找预编译文件的规矩改名放到 APK 旁边：
#   dalvik-cache/arm64/system@product@priv-app@GmsCore@GmsCore.apk@classes.vdex
#   → /system/product/priv-app/GmsCore/oat/arm64/GmsCore.vdex（.dex→.odex，.art→.art）
# 叠一层进镜像，只给这层按镜像自己的规则打 SELinux 标签（和 add-selinux.sh 的增量补丁同一套做法）。
#
# 安全性：安卓开机时会核对预编译文件（APK 校验和、启动类路径校验和、类加载器上下文、编译档位），对不上就当没有、
# 照旧现编译——最坏情况和现在一样，不会开不了机。来源手机必须正是这个镜像开的（脚本会核对镜像 ID）。
# 原镜像留成 <镜像>-prepreopt（回滚：docker tag <镜像>-prepreopt <镜像>）；新镜像加标签 prism.preopt=1；重复跑会跳过。
#
# 用法（root，板子上）：sh host/image/add-preopt.sh <镜像> <来源手机 ID>
#   例：sh host/image/add-preopt.sh prism-redroid-mali:15-gms-wifi-tel-apps 2e9c11750847
set -eu
img=$1; src=$2
B=${PP_BUILD:-/mmc/pp-build}
PROXY=${PP_PROXY:-http://127.0.0.1:7897}
DATA=${PP_DATA:-/mmc/pp-data}
log(){ echo "$(date +%T) [preopt] $*"; }
die(){ echo "[preopt] 错误：$*" >&2; exit 1; }

# ---- 打标签（和 add-selinux.sh 的 label_inputs / label_layers 一样，这里只打最上面一层）----
label_inputs() {
  rcid=$(docker create "$1" /system/bin/sh)
  docker cp "$rcid:/vendor/etc/selinux/precompiled_sepolicy" "$2/policy" >/dev/null || { docker rm "$rcid" >/dev/null; die "镜像里没有 precompiled_sepolicy"; }
  : > "$2/file_contexts"
  for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
           /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
    docker cp "$rcid:$f" "$2/fc.part" >/dev/null 2>&1 && cat "$2/fc.part" >> "$2/file_contexts" || true
  done
  rm -f "$2/fc.part"; docker rm "$rcid" >/dev/null
}
label_top_layer() {
  lw=$1; li=$2
  docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$li" > "$lw/layers"
  DR=$(docker info -f '{{.DockerRootDir}}')
  # 装 setfiles：板子直连 Debian 源会被墙卡死（2026-12-11 实测 apt-get update 挂住），走板子自己的出网代理
  # pp-out（127.0.0.1:7897，先直连、不通走节点），所以容器用宿主机网络；已经下过的 deb 在 aptcache 里复用。
  docker run --rm --privileged --platform linux/arm64 --network host \
    -e http_proxy="$PROXY" -e https_proxy="$PROXY" \
    -v "$lw:/w" -v "$DR:$DR" -v "$B/kmod/aptcache:/aptc" debian:12-slim bash -ec '
    A="-o Acquire::http::Timeout=30 -o Acquire::Retries=2 -o Dir::Cache::Archives=/aptc"
    timeout 300 apt-get $A update -qq >/dev/null 2>&1 || true
    timeout 300 apt-get $A install -y -qq --no-install-recommends policycoreutils python3 >/dev/null 2>&1 || true
    command -v setfiles >/dev/null && command -v python3 >/dev/null || { echo "装不上 setfiles（apt 不通）" >&2; exit 3; }
    mount -t selinuxfs selinuxfs /sys/fs/selinux
    python3 -c "
import os
d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
    while read -r L; do
      [ -d "$L" ] || continue
      setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "^setfiles: Could not set context\|No such file" | tail -3 || true
    done < /w/layers
  '
}

[ "$(id -u)" = 0 ] || die "请用 root 运行"
docker image inspect "$img" >/dev/null 2>&1 || die "没有镜像 $img"
if [ "$(docker image inspect -f '{{index .Config.Labels "prism.preopt"}}' "$img")" = 1 ]; then
  log "$img 已经补过预编译文件（prism.preopt=1），跳过"; exit 0
fi
# 来源手机必须正是这个镜像开的：预编译结果和镜像的启动类路径绑定，别的镜像编的不能用
want=$(docker image inspect -f '{{.Id}}' "$img")
got=$(docker inspect -f '{{.Image}}' "pp-$src" 2>/dev/null) || die "没有手机容器 pp-$src"
[ "$want" = "$got" ] || die "手机 $src 不是用 $img 开的机（镜像 ID 对不上），它编的预编译文件不能用"
dc="$DATA/phones/$src/data/dalvik-cache/arm64"
[ -d "$dc" ] || die "读不到 $dc（手机的数据盘没挂着？先开一次机再关）"

W=$(mktemp -d "$B/preopt.XXXX")
trap 'rm -rf "$W"' EXIT
mkdir -p "$W/ctx"
# 镜像里某个路径在不在：直接看各层目录（不用把几百 MB 的 APK 拷出来）
layers=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}:{{.GraphDriver.Data.LowerDir}}' "$img" | tr ':' ' ')
in_image() { for L in $layers; do [ -e "$L$1" ] && return 0; done; return 1; }
n=0; apps=""
for f in "$dc"/system@product@*@classes.* "$dc"/system@system_ext@*@classes.*; do
  [ -f "$f" ] || continue
  b=$(basename "$f")                       # system@product@priv-app@GmsCore@GmsCore.apk@classes.vdex
  ext=${b##*@classes.}                     # vdex / dex / art
  apk=/$(echo "${b%@classes.*}" | tr '@' '/')   # /system/product/priv-app/GmsCore/GmsCore.apk
  case "$ext" in dex) oext=odex ;; vdex|art) oext=$ext ;; *) continue ;; esac
  name=$(basename "$apk" .apk); dir=$(dirname "$apk")
  # 镜像里得有这个 APK，且原来没有 oat 目录（有的说明镜像自带，不动）
  in_image "$apk" || { log "跳过 $apk（镜像里没有）"; continue; }
  if in_image "$dir/oat"; then log "跳过 $apk（镜像自带 oat）"; continue; fi
  mkdir -p "$W/ctx$dir/oat/arm64"
  cp "$f" "$W/ctx$dir/oat/arm64/$name.$oext"
  n=$((n + 1)); case " $apps " in *" $name "*) ;; *) apps="$apps $name" ;; esac
done
[ "$n" -gt 0 ] || die "来源手机里没找到可用的预编译文件"
find "$W/ctx" -type d -exec chmod 755 {} +; find "$W/ctx" -type f -exec chmod 644 {} +
log "收集到 $n 个文件，$(echo $apps | wc -w) 个应用：$apps（共 $(du -sh "$W/ctx" | cut -f1)）"

# 先用临时名字建新镜像、打标签、逐个文件核对；全部通过才把正式名字换过去（中途任何一步失败，正式镜像都没动过）
new="$img-preopt-new"
printf 'FROM %s\nCOPY ctx/ /\nLABEL prism.preopt=1\n' "$img" > "$W/Dockerfile"
docker build -q -t "$new" "$W" >/dev/null || die "新层没建成（正式镜像没动）"
label_inputs "$new" "$W"
label_top_layer "$W" "$new" || die "打 SELinux 标签失败（正式镜像没动，临时镜像 $new 可删）"
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$new")
python3 - "$up" <<'PY' || die "新层有文件没打上 SELinux 标签（正式镜像没动，临时镜像 $new 可删）"
import os, sys
up = sys.argv[1]; bad = []; n = 0; labs = set()
for root, dirs, files in os.walk(os.path.join(up, "system")):
    for f in files:
        if not f.endswith((".odex", ".vdex", ".art")):
            continue
        n += 1
        try:
            labs.add(os.getxattr(os.path.join(root, f), "security.selinux").decode().strip("\0"))
        except OSError:
            bad.append(f)
print("核对 %d 个文件，标签：%s" % (n, " ".join(sorted(labs))))
sys.exit(1 if bad or n == 0 else 0)
PY
docker image inspect "$img-prepreopt" >/dev/null 2>&1 || docker tag "$img" "$img-prepreopt"
docker tag "$new" "$img" && docker rmi "$new" >/dev/null
log "✓ $img：补了 $n 个预编译文件；原镜像在 $img-prepreopt（回滚：docker tag $img-prepreopt $img）"
