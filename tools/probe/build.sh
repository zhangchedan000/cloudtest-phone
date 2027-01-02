#!/usr/bin/env bash
# 编译功能体检探针 → tools/probe/pp-probe.apk（提交进仓库，板子上直接下载安装）。
# 用法：bash tools/probe/build.sh   （要 JDK 17+；android.jar、d8、apksig 下载到缓存并核对 sha256）
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
CACHE=${PP_SDK_CACHE:-$HOME/.cache/prism-phone-sdk}
R8_VERSION=8.13.25; R8_SHA256=0d4f2f68c4fcbc9434eff122f41feb6fb1d98efd2faa530cec1abacab1cea03d
PLATFORM=platform-35_r02.zip; PLATFORM_SHA256=0988cacad01b38a18a47bac14a0695f246bc76c1b06c0eeb8eb0dc825ab0c8e0
APKSIG_VERSION=8.7.3; APKSIG_SHA256=c070ed1394629d74641aa0906f60b2ffa1ee77e6366a1f93437f59717b1aeb89
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT; mkdir -p "$CACHE"
fetch() {
  if [ ! -f "$CACHE/$1" ] || [ "$(sha256sum "$CACHE/$1" | cut -d' ' -f1)" != "$3" ]; then
    curl -fsSL --retry 3 -o "$CACHE/$1.part" "$2"
    got=$(sha256sum "$CACHE/$1.part" | cut -d' ' -f1); [ "$got" = "$3" ] || { echo "$1 的 sha256 不对：$got" >&2; exit 1; }
    mv "$CACHE/$1.part" "$CACHE/$1"
  fi
}
fetch r8.jar "https://dl.google.com/android/maven2/com/android/tools/r8/$R8_VERSION/r8-$R8_VERSION.jar" "$R8_SHA256"
fetch "$PLATFORM" "https://dl.google.com/android/repository/$PLATFORM" "$PLATFORM_SHA256"
fetch apksig.jar "https://dl.google.com/android/maven2/com/android/tools/build/apksig/$APKSIG_VERSION/apksig-$APKSIG_VERSION.jar" "$APKSIG_SHA256"
unzip -o -q -j "$CACHE/$PLATFORM" '*/android.jar' -d "$WORK"
mkdir "$WORK/cls" "$WORK/dex"
javac -nowarn -encoding UTF-8 --release 11 -cp "$WORK/android.jar" -d "$WORK/cls" "$HERE/Probe.java" 2>&1 | grep -v '^Note:' || true
ls "$WORK/cls/test/qphone/probe/Probe.class" >/dev/null
java -cp "$CACHE/r8.jar" com.android.tools.r8.D8 --release --min-api 29 --lib "$WORK/android.jar" --output "$WORK/dex" $(find "$WORK/cls" -name '*.class')
python3 "$HERE/manifest.py" "$WORK/dex/classes.dex" "$WORK/u.apk"
[ -f "$CACHE/probe-key.p12" ] || keytool -genkeypair -keystore "$CACHE/probe-key.p12" -storetype PKCS12 -alias probe -dname CN=PPProbe -keyalg RSA -keysize 2048 -validity 9000 -storepass android -keypass android >/dev/null 2>&1
javac -nowarn -cp "$CACHE/apksig.jar" -d "$WORK" "$HERE/Sign.java"
java -cp "$CACHE/apksig.jar:$WORK" Sign "$CACHE/probe-key.p12" "$WORK/u.apk" "$HERE/pp-probe.apk"
echo "编译完成：$HERE/pp-probe.apk（$(stat -c %s "$HERE/pp-probe.apk") 字节）"
