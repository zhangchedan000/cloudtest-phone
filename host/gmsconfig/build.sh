#!/usr/bin/env bash
# 商店版手机开机挂进 /odm/overlay 的静态资源覆盖包：把框架的「设备配置者」设成谷歌服务（踩坑 #286）。
# 产物 host/gmsconfig/gmsconfig.apk 提交进仓库；agent/build.sh 拷进管家。要 JDK 17+。
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
CACHE=${PP_SDK_CACHE:-$HOME/.cache/prism-phone-sdk}
AAPT2=8.7.3-12006047; AAPT2_SHA256=028916a040b58f34c9c89984e1bc48f8da6581662014f2b66391860def8b9c36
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
fetch aapt2.jar "https://dl.google.com/android/maven2/com/android/tools/build/aapt2/$AAPT2/aapt2-$AAPT2-linux.jar" "$AAPT2_SHA256"
fetch "$PLATFORM" "https://dl.google.com/android/repository/$PLATFORM" "$PLATFORM_SHA256"
fetch apksig.jar "https://dl.google.com/android/maven2/com/android/tools/build/apksig/$APKSIG_VERSION/apksig-$APKSIG_VERSION.jar" "$APKSIG_SHA256"
unzip -o -q "$CACHE/aapt2.jar" aapt2 -d "$WORK" && chmod +x "$WORK/aapt2"
unzip -o -q -j "$CACHE/$PLATFORM" '*/android.jar' -d "$WORK"
"$WORK/aapt2" compile --dir "$HERE/res" -o "$WORK/res.zip"
"$WORK/aapt2" link -I "$WORK/android.jar" --manifest "$HERE/AndroidManifest.xml" --min-sdk-version 34 --target-sdk-version 35 \
  --no-version-vectors -o "$WORK/u.apk" "$WORK/res.zip"
[ -f "$CACHE/probe-key.p12" ] || keytool -genkeypair -keystore "$CACHE/probe-key.p12" -storetype PKCS12 -alias probe -dname CN=PPProbe -keyalg RSA -keysize 2048 -validity 9000 -storepass android -keypass android >/dev/null 2>&1
javac -nowarn -cp "$CACHE/apksig.jar" -d "$WORK" "$HERE/../../tools/probe/Sign.java"
java -cp "$CACHE/apksig.jar:$WORK" Sign "$CACHE/probe-key.p12" "$WORK/u.apk" "$HERE/gmsconfig.apk"
(cd "$HERE" && sha256sum gmsconfig.apk > SHA256SUMS)
echo "编译完成：$HERE/gmsconfig.apk（$(stat -c %s "$HERE/gmsconfig.apk") 字节）"
