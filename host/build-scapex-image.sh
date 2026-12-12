#!/usr/bin/env bash
# 安卓 16 带商店：把补了「高级保护」来源的安全中心配置写回镜像自带的 com.android.permission.apex，
# 产出 <base>-scapex（LABEL prism.scapex=1）。
#
# 为什么（踩坑 #260）：谷歌服务在安卓 16 上开机会往安全中心报 AdvancedProtection（安卓 15 没这功能，所以不崩），
# AOSP 自带配置里没有这个来源 → 系统拒收抛异常 → 谷歌服务进程崩。不关安全中心，给配置补上这一条。
# 资源覆盖包（RRO）试过不行：安全中心在 system_server 开机早期就读配置，那时覆盖包还没挂上。
#
# 做法（全用 AOSP 公开的测试密钥，和镜像原来的签名一模一样，签名/公钥全部核对一致才往下走）：
#   1) 从镜像取 /system/apex/com.android.permission.apex，拆出 apex_payload.img（ext4 + dm-verity 哈希树）。
#   2) 从 payload 取 SafetyCenterResources.apk，只换 res/raw-v36/safety_center_config.xml，
#      用 AOSP com.android.safetycenter.resources 密钥按原样（只 v3）重签。
#   3) payload 是满的（只剩 8 块）而且开了 shared_blocks（相同块去重），没法用 debugfs 换文件 →
#      要求新 apk 和原来【字节数一样】，按 apk 占的块原地覆盖（覆盖前核对这些块没有被别的文件共用）。
#   4) avbtool 用 AOSP com.android.permission 密钥、原来的 salt 重做哈希树 + vbmeta（apex_pubkey 不变）。
#   5) payload 同样大小写回 apex 原位置，外层用 AOSP com.android.permission 证书重签（保留对齐）。
#   6) docker build FROM 镜像 COPY 回 /system/apex → setfiles 给新层打 SELinux 标签（校验 system_file）。
#
# 用法（root，ARM64 板子，有 docker + debian:12-slim + java + avbtool + debugfs + python3）：
#   bash host/build-scapex-image.sh prism-redroid-mali:16-gms-wifi-tel-apps
set -euo pipefail
log() { printf '[scapex] %s\n' "$*"; }
die() { printf '[scapex] 错误：%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "请用 root 运行"
for c in docker java avbtool openssl debugfs python3 unzip curl; do command -v "$c" >/dev/null || die "缺必需工具 $c"; done
base=${1:?用法：build-scapex-image.sh <镜像>}
docker image inspect "$base" >/dev/null 2>&1 || die "基础镜像不在：$base"
here=$(cd "$(dirname "$0")" && pwd)
XML="$here/safetycenter/safety_center_config-v36.xml"; [ -f "$XML" ] || die "缺 $XML"
B=${PP_BUILD:-/opt/prism-phone}
if [ "$B" = /opt/prism-phone ] && mountpoint -q /mmc 2>/dev/null; then B=/mmc/pp-build; fi
TOOLS=${PP_TOOLS:-$B/tools}; aptc="$B/kmod/aptcache"; mkdir -p "$TOOLS" "$aptc"
APKSIGNER_JAR="$TOOLS/apksigner.jar"; [ -f "$APKSIGNER_JAR" ] || die "缺 $APKSIGNER_JAR"
docker image inspect debian:12-slim >/dev/null 2>&1 || die "缺 debian:12-slim 镜像（setfiles 打标签要用）"

# ---- AOSP 公开测试密钥（android-16.0.0_r1，packages/modules/Permission）----
K="$TOOLS/aosp-permission"; mkdir -p "$K"
G=https://android.googlesource.com/platform/packages/modules/Permission/+/refs/tags/android-16.0.0_r1
for f in com.android.permission.pem com.android.permission.avbpubkey com.android.permission.pk8 com.android.permission.x509.pem \
         SafetyCenter/Resources/com.android.safetycenter.resources.pk8 SafetyCenter/Resources/com.android.safetycenter.resources.x509.pem; do
  n=$(basename "$f"); [ -s "$K/$n" ] && continue
  curl -fsSL "$G/$f?format=TEXT" | base64 -d > "$K/$n.part" && mv "$K/$n.part" "$K/$n" || die "取 $n 失败"
done
SC_FP=366f75e331af7cd858d44815dfc1e4f403b68093b7592ed71fd682b9f3af4cf7   # 原 SafetyCenterResources.apk 的签名证书
fpof() { java -jar "$APKSIGNER_JAR" verify --print-certs "$1" 2>/dev/null | grep -i "Signer #1 certificate SHA-256" | head -1 | awk '{print $NF}'; }

out="${base}-scapex"
W=$(mktemp -d "$B/tmp-scapex.XXXX"); trap 'rm -rf "$W"' EXIT
cd "$W"

# ---- 1) 取 apex、拆 payload，核对公钥 ----
cid=$(docker create "$base" /system/bin/sh)
docker cp "$cid:/system/apex/com.android.permission.apex" orig.apex >/dev/null || { docker rm "$cid" >/dev/null; die "镜像里没有 /system/apex/com.android.permission.apex"; }
docker rm "$cid" >/dev/null
unzip -q orig.apex apex_payload.img apex_pubkey
cmp -s apex_pubkey "$K/com.android.permission.avbpubkey" || die "apex 公钥不是 AOSP 测试密钥，不能原样重签"
APEX_FP=$(fpof orig.apex); [ -n "$APEX_FP" ] || die "读不出 apex 外层签名"
log "apex 公钥 = AOSP；外层证书 $APEX_FP"
part_size=$(stat -c %s apex_payload.img)
salt=$(avbtool info_image --image apex_payload.img | awk '/Salt:/{print $2}')
[ -n "$salt" ] || die "读不出哈希树 salt"
avbtool info_image --image apex_payload.img | grep -q "FEC num roots: *0" || die "payload 带 FEC，本脚本没处理"

# ---- 2) 取 apk、换配置、重签 ----
apkdir=$(debugfs -R "ls -p /priv-app" apex_payload.img 2>/dev/null | awk -F/ '$6 ~ /^SafetyCenterResources/{print $6}')
[ -n "$apkdir" ] || die "payload 里找不到 /priv-app/SafetyCenterResources*"
P="/priv-app/$apkdir/SafetyCenterResources.apk"
debugfs -R "dump $P orig.apk" apex_payload.img >/dev/null 2>&1
[ "$(fpof orig.apk)" = "$SC_FP" ] || die "SafetyCenterResources.apk 证书不对"
python3 - orig.apk "$XML" res/raw-v36/safety_center_config.xml new-unsigned.apk <<'PY'
# 原包字节布局一点不动，只换这一个条目的压缩数据（本地头 extra 补零凑回原长度），去掉原签名块。
# 这样新 apk 签完和原来一样大，才能原地覆盖 payload 里的块。配置里的注释去掉、只留一行版权，压缩后不比原来长。
import struct, zlib, sys, re
src, xml, name, out = sys.argv[1], sys.argv[2], sys.argv[3].encode(), sys.argv[4]
d = bytearray(open(src, 'rb').read())
e = d.rfind(b'PK\x05\x06'); n = struct.unpack('<H', d[e+10:e+12])[0]
cd_off, = struct.unpack('<I', d[e+16:e+20])
assert d[cd_off-16:cd_off] == b'APK Sig Block 42', '原 apk 没有签名块'
sb_end = cd_off - 8 - struct.unpack('<Q', d[cd_off-24:cd_off-16])[0]   # 签名块起点 = 条目区结尾
raw = open(xml, 'rb').read().decode()
raw = re.sub(r'<!--.*?-->\s*', '', raw, flags=re.S)
raw = '<!-- Copyright (C) 2024 The Android Open Source Project. Licensed under the Apache License, Version 2.0. -->\n' + raw
raw = raw.encode()
co = zlib.compressobj(9, zlib.DEFLATED, -15); comp = co.compress(raw) + co.flush()
crc = zlib.crc32(raw) & 0xffffffff
p = cd_off; hit = 0
for _ in range(n):
    fnl, exl, cml = struct.unpack('<HHH', d[p+28:p+34])
    if d[p+46:p+46+fnl] == name:
        lh, = struct.unpack('<I', d[p+42:p+46]); ocs, = struct.unpack('<I', d[p+20:p+24])
        lfn, lex = struct.unpack('<HH', d[lh+26:lh+30])
        fl, meth = struct.unpack('<HH', d[lh+6:lh+10]); assert meth == 8
        dd = 16 if fl & 8 else 0                           # 有数据描述符（PK0708 + crc + 两个长度）
        if dd: assert d[lh+30+lfn+lex+ocs:lh+30+lfn+lex+ocs+4] == b'PK\x07\x08'
        room = lex + ocs                                   # 原 extra + 原数据 的总长
        assert len(comp) <= room, '新配置压缩后 %d 字节，超出可用 %d' % (len(comp), room)
        nex = room - len(comp)
        assert nex <= 0xffff
        hdr = bytearray(d[lh:lh+30]); hdr[28:30] = struct.pack('<H', nex)
        if not dd: hdr[14:26] = struct.pack('<III', crc, len(comp), len(raw))
        blob = bytes(hdr) + bytes(d[lh+30:lh+30+lfn]) + b'\x00' * nex + comp
        if dd: blob += struct.pack('<IIII', 0x08074b50, crc, len(comp), len(raw))
        assert len(blob) == 30 + lfn + lex + ocs + dd
        d[lh:lh+len(blob)] = blob
        d[p+16:p+28] = struct.pack('<III', crc, len(comp), len(raw)); hit = 1
    p += 46 + fnl + exl + cml
assert hit, 'apk 里没有 ' + name.decode()
cd = bytes(d[cd_off:e]); eocd = bytearray(d[e:])
eocd[16:20] = struct.pack('<I', sb_end)
open(out, 'wb').write(bytes(d[:sb_end]) + cd + bytes(eocd))
print('新配置 %d 字节（压缩 %d），原条目可用 %d' % (len(raw), len(comp), room))
PY
java -jar "$APKSIGNER_JAR" sign --key "$K/com.android.safetycenter.resources.pk8" --cert "$K/com.android.safetycenter.resources.x509.pem" \
  --v1-signing-enabled false --v2-signing-enabled false --v3-signing-enabled true \
  --out new.apk new-unsigned.apk >sign.log 2>&1 || { tail -5 sign.log >&2; die "apk 重签失败"; }
[ "$(fpof new.apk)" = "$SC_FP" ] || die "重签后 apk 证书不对"
os=$(stat -c %s orig.apk)
# 板子上的 apksigner 签名块不按 4096 补齐，比原包短。用签名格式里专门的「补齐」条目（ID 0x42726577，
# 校验时会跳过，签名不覆盖签名块本身）把签名块撑到原来的大小，再改 EOCD 里的中央目录偏移。
python3 - new.apk "$os" <<'PY'
import struct, sys
f, want = sys.argv[1], int(sys.argv[2])
d = open(f, 'rb').read()
e = d.rfind(b'PK\x05\x06'); cd, = struct.unpack('<I', d[e+16:e+20])
assert d[cd-16:cd] == b'APK Sig Block 42'
sz, = struct.unpack('<Q', d[cd-24:cd-16]); start = cd - 8 - sz
need = want - len(d)
if need == 0: sys.exit(0)
assert need >= 12, '新 apk 比原来大或只差 %d 字节，没法补' % need
pairs = d[start+8:cd-24]
pair = struct.pack('<QI', need - 8, 0x42726577) + b'\x00' * (need - 12)
nsz = sz + need
blk = struct.pack('<Q', nsz) + pairs + pair + struct.pack('<Q', nsz) + b'APK Sig Block 42'
eocd = bytearray(d[e:]); eocd[16:20] = struct.pack('<I', cd + need)
open(f, 'wb').write(d[:start] + blk + d[cd:e] + bytes(eocd))
PY
java -jar "$APKSIGNER_JAR" verify new.apk >/dev/null 2>&1 || die "补齐签名块后 apk 校验不过"
ns=$(stat -c %s new.apk)
[ "$os" = "$ns" ] || die "新 apk 大小 $ns ≠ 原来 $os（改配置时控制一下长度）"
log "新 apk 重签 OK，大小和原来一样（$ns 字节）"

# ---- 3) 原地覆盖 apk 占的块 ----
debugfs -R "blocks $P" apex_payload.img 2>/dev/null > blocks.txt
python3 - apex_payload.img orig.apk new.apk blocks.txt <<'PY'
import sys, hashlib
img, oa, na, bl = sys.argv[1:5]
bs = 4096
blocks = [int(x) for x in open(bl).read().split()]
old, new = open(oa, 'rb').read(), open(na, 'rb').read()
assert len(blocks) == (len(old) + bs - 1) // bs, 'apk 块数对不上'
f = open(img, 'r+b'); data = f.read()
cnt = {}
for i in range(len(data) // bs):
    h = hashlib.sha1(data[i*bs:(i+1)*bs]).digest(); cnt[h] = cnt.get(h, 0) + 1
changed = 0
for i, b in enumerate(blocks):
    o, nn = old[i*bs:(i+1)*bs], new[i*bs:(i+1)*bs]
    assert data[b*bs:b*bs+len(o)] == o, '块 %d 内容和 apk 对不上' % b
    if o == nn: continue
    full = data[b*bs:(b+1)*bs]
    assert cnt[hashlib.sha1(full).digest()] == 1, '块 %d 可能被别的文件共用，不敢覆盖' % b
    f.seek(b*bs); f.write(nn); changed += 1
f.close(); print('覆盖了 %d 块' % changed)
PY
debugfs -R "dump $P check.apk" apex_payload.img >/dev/null 2>&1
cmp -s check.apk new.apk || die "写回后读出来的 apk 不一致"

# ---- 4) 重做哈希树 + vbmeta ----
avbtool erase_footer --image apex_payload.img
data_size=$(stat -c %s apex_payload.img); P=$part_size
# 板子上的 avbtool 没有 --dynamic_partition_size：自己从原大小往上找，直到装得下（多出的是 4096 的整数倍）
while :; do
  mx=$(avbtool add_hashtree_footer --partition_size "$P" --calc_max_image_size --do_not_generate_fec --hash_algorithm sha256)
  [ "$mx" -ge "$data_size" ] && break; P=$((P + 4096))
done
log "payload 分区大小 $part_size → $P"
avbtool add_hashtree_footer --image apex_payload.img --partition_size "$P" --partition_name "" \
  --algorithm SHA256_RSA4096 --key "$K/com.android.permission.pem" --salt "$salt" --hash_algorithm sha256 \
  --prop apex.key:com.android.permission --do_not_generate_fec
[ "$(stat -c %s apex_payload.img)" = "$P" ] || die "payload 大小不对"
avbtool verify_image --image apex_payload.img --key "$K/com.android.permission.pem" >/dev/null 2>&1 || die "payload 校验失败"
log "payload 哈希树重做 OK"

# ---- 5) 写回 apex、外层重签 ----
python3 - orig.apex apex_payload.img new-unsigned.apex <<'PY'
# 换第一个条目 apex_payload.img（原样存放）；大小变了就把后面的条目整体后移同样字节数（4096 的倍数，对齐不变）。
import sys, struct, zlib
a = bytes(open(sys.argv[1], 'rb').read()); p = open(sys.argv[2], 'rb').read()
assert a[:4] == b'PK\x03\x04' and a[30:30+16] == b'apex_payload.img', 'apex_payload.img 不是第一个条目'
fnl, exl = struct.unpack('<HH', a[26:30]); off = 30 + fnl + exl
fl, meth = struct.unpack('<HH', a[6:10]); osz, = struct.unpack('<I', a[22:26])
assert meth == 0 and not (fl & 8), 'payload 条目不是原样存放'
delta = len(p) - osz; assert delta % 4096 == 0
crc = zlib.crc32(p) & 0xffffffff
hdr = bytearray(a[:off]); hdr[14:26] = struct.pack('<III', crc, len(p), len(p))
e = a.rfind(b'PK\x05\x06'); cd, = struct.unpack('<I', a[e+16:e+20])
if a[cd-16:cd] == b'APK Sig Block 42':      # 去掉旧签名块，重签会重新加
    sb = cd - 8 - struct.unpack('<Q', a[cd-24:cd-16])[0]
else:
    sb = cd
body = bytes(hdr) + p + a[off+osz:sb]
c = bytearray(a[cd:e]); q = 0
while q < len(c) and c[q:q+4] == b'PK\x01\x02':
    fl2, el, cl = struct.unpack('<HHH', c[q+28:q+34]); lho, = struct.unpack('<I', c[q+42:q+46])
    if c[q+46:q+46+fl2] == b'apex_payload.img': c[q+16:q+28] = struct.pack('<III', crc, len(p), len(p))
    elif lho > 0: c[q+42:q+46] = struct.pack('<I', lho + delta)
    q += 46 + fl2 + el + cl
eo = bytearray(a[e:]); eo[16:20] = struct.pack('<I', len(body))
open(sys.argv[3], 'wb').write(body + bytes(c) + bytes(eo))
PY
java -jar "$APKSIGNER_JAR" sign --key "$K/com.android.permission.pk8" --cert "$K/com.android.permission.x509.pem" \
  --out new.apex new-unsigned.apex >sign.log 2>&1 || { tail -5 sign.log >&2; die "apex 外层重签失败"; }
[ "$(fpof new.apex)" = "$APEX_FP" ] || die "apex 外层证书和原来不一致"
python3 -c "
import zipfile,sys
o=zipfile.ZipFile('orig.apex').getinfo('apex_payload.img'); n=zipfile.ZipFile('new.apex').getinfo('apex_payload.img')
z=zipfile.ZipFile('new.apex'); z.testzip(); n=z.getinfo('apex_payload.img'); hdr=open('new.apex','rb').read(30+16+65535)
import struct; ex=struct.unpack('<H',hdr[28:30])[0]
sys.exit(0 if (n.header_offset==0 and n.compress_type==0 and (30+16+ex)%4096==0) else 1)" || die "重签后 apex_payload.img 位置/对齐不对"
log "apex 重签 OK"

# ---- 6) 打进镜像 + SELinux 标签 ----
mkdir -p ctx/system/apex; cp new.apex ctx/system/apex/com.android.permission.apex; chmod 644 ctx/system/apex/com.android.permission.apex
printf 'FROM %s\nLABEL prism.scapex=1\nCOPY ctx/ /\n' "$base" > Dockerfile
(docker build -q -t "$out" .) >/dev/null
cid=$(docker create "$out" /system/bin/sh)
docker cp "$cid:/vendor/etc/selinux/precompiled_sepolicy" policy >/dev/null || { docker rm "$cid">/dev/null; die "没有 precompiled_sepolicy"; }
: > file_contexts
for f in /system/etc/selinux/plat_file_contexts /system_ext/etc/selinux/system_ext_file_contexts \
         /product/etc/selinux/product_file_contexts /vendor/etc/selinux/vendor_file_contexts /odm/etc/selinux/odm_file_contexts; do
  docker cp "$cid:$f" fc.part >/dev/null 2>&1 && cat fc.part >> file_contexts || true
done
rm -f fc.part; docker rm "$cid" >/dev/null
docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out" > layers
DR=$(docker info -f '{{.DockerRootDir}}')
docker run --rm --privileged --platform linux/arm64 -v "$W:/w" -v "$DR:$DR" -v "$aptc:/aptc" debian:12-slim bash -ec '
  apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq --no-install-recommends -o Dir::Cache::Archives=/aptc policycoreutils python3 >/dev/null 2>&1; }
  mount -t selinuxfs selinuxfs /sys/fs/selinux
  python3 -c "import os; d=open(\"/w/policy\",\"rb\").read(); fd=os.open(\"/sys/fs/selinux/load\",os.O_WRONLY); assert os.write(fd,d)==len(d); os.close(fd)"
  while read -r L; do [ -d "$L" ] || continue; setfiles -F -r "$L" /w/file_contexts "$L" 2>&1 | grep -v "Could not set context\|No such file" | tail -3 || true; done < /w/layers
'
up=$(docker image inspect -f '{{.GraphDriver.Data.UpperDir}}' "$out")
lbl=$(python3 -c "import os,sys; print(os.getxattr(sys.argv[1],'security.selinux').rstrip(b'\x00').decode())" "$up/system/apex/com.android.permission.apex" 2>/dev/null || echo "<无>")
log "标签：com.android.permission.apex = $lbl"
case "$lbl" in *system_file*) : ;; *) die "标签不对（$lbl）" ;; esac
log "完成：$out"
echo "$out"
