#!/usr/bin/env bash
# 编安全中心配置补丁（RRO 资源覆盖包）→ out/SafetyCenterConfigOverlay-unsigned.apk（入库；签名在板子上
# build-scoverlay-image.sh 里用 AOSP shared key 做）。
# 只含一个原样存放的 res/raw-v36/safety_center_config.xml（只对安卓 16 生效），没有代码。
# 用法：x86_64 Linux + java（用 apktool 2.10.0 jar 里自带的 aapt2 和 android-framework.jar）。
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
J=${PP_APKTOOL:-$T/apktool.jar}
[ -f "$J" ] || curl -fsSL -o "$J" https://github.com/iBotPeaches/Apktool/releases/download/v2.10.0/apktool_2.10.0.jar
(cd "$T" && unzip -q -o "$J" prebuilt/linux/aapt2_64 brut/androlib/android-framework.jar && chmod +x prebuilt/linux/aapt2_64)
A="$T/prebuilt/linux/aapt2_64"
"$A" compile --dir "$HERE/res" -o "$T/res.zip"
mkdir -p "$HERE/out"
"$A" link -o "$HERE/out/SafetyCenterConfigOverlay-unsigned.apk" -I "$T/brut/androlib/android-framework.jar" \
  --manifest "$HERE/AndroidManifest.xml" "$T/res.zip"
unzip -l "$HERE/out/SafetyCenterConfigOverlay-unsigned.apk"
