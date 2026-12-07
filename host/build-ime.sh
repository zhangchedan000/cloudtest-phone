#!/usr/bin/env bash
# 编译「极简输入法」APK（host/ime/）。
#
# 作用：装进云手机后，电脑键盘打的字由管家发广播给它，它用输入法框架的
#       commitText 提交进当前输入框——跟真人用手机软键盘打字走同一条路，
#       比 adb `input text` 注入更真实。见 agent 文本输入（control.go）。
#
# 环境：amd64 机器（云容器/阿什本），装了 Android SDK（build-tools;34.0.0 +
#       platforms;android-34）。SDK 根目录用 ANDROID_SDK_ROOT，默认 /opt/asdk。
#       没有就先：
#         sdkmanager --sdk_root=$SDK "build-tools;34.0.0" "platforms;android-34"
#
# 产物：host/ime/ppime.apk（debug key 自签；普通安装 + ime set 即可，不需平台签名）。
set -euo pipefail

SDK=${ANDROID_SDK_ROOT:-/opt/asdk}
BT="$SDK/build-tools/34.0.0"
AJAR="$SDK/platforms/android-34/android.jar"
HERE=$(cd "$(dirname "$0")" && pwd)
SRC="$HERE/ime"
OUT="$SRC/build"

[ -x "$BT/aapt2" ] || { echo "缺 aapt2（$BT）——先装 build-tools;34.0.0"; exit 1; }
[ -f "$AJAR" ] || { echo "缺 android.jar（$AJAR）——先装 platforms;android-34"; exit 1; }

rm -rf "$OUT"; mkdir -p "$OUT/gen" "$OUT/classes"

echo "== aapt2 compile res =="
"$BT/aapt2" compile --dir "$SRC/res" -o "$OUT/res-c.zip"

echo "== aapt2 link（生成含资源+manifest 的 base.apk）=="
"$BT/aapt2" link -o "$OUT/base.apk" -I "$AJAR" \
  --manifest "$SRC/AndroidManifest.xml" \
  -R "$OUT/res-c.zip" \
  --java "$OUT/gen" \
  --min-sdk-version 29 --target-sdk-version 34

echo "== javac =="
find "$SRC/java" "$OUT/gen" -name '*.java' > "$OUT/srcs.txt"
javac -source 8 -target 8 -bootclasspath "$AJAR" -classpath "$AJAR" \
  -d "$OUT/classes" @"$OUT/srcs.txt"

echo "== d8 -> classes.dex =="
"$BT/d8" --min-api 29 --output "$OUT" $(find "$OUT/classes" -name '*.class')

echo "== 把 classes.dex 塞进 base.apk =="
cp "$OUT/base.apk" "$OUT/unsigned.apk"
( cd "$OUT" && zip -q unsigned.apk classes.dex )

echo "== zipalign =="
"$BT/zipalign" -p -f 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"

echo "== 签名（debug key，不存在就生成）=="
KS="$SRC/debug.keystore"
if [ ! -f "$KS" ]; then
  keytool -genkeypair -keystore "$KS" -storepass android -keypass android \
    -alias ppime -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=ppime" >/dev/null 2>&1
fi
"$BT/apksigner" sign --ks "$KS" --ks-pass pass:android --key-pass pass:android \
  --out "$SRC/ppime.apk" "$OUT/aligned.apk"

echo "== 完成 =="
"$BT/apksigner" verify --print-certs "$SRC/ppime.apk" | head -2
ls -l "$SRC/ppime.apk"

# 顺手刷新管家里内置（embed）的那份：管家开机把它预装进每台手机（preinstall_builtin.go，go:embed）。
# 板子是从源码编管家的，所以这份 apk 必须在仓库里；在这儿自动拷过去，省得忘了手动同步版本。
EMBED="$HERE/../agent/internal/phones/pp-ime.apk"
if [ -d "$(dirname "$EMBED")" ]; then
  cp "$SRC/ppime.apk" "$EMBED"
  echo "已同步内置预装：$EMBED（$(sha256sum "$EMBED" | cut -c1-16)…）"
fi
