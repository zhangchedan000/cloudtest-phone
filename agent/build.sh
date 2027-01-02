#!/usr/bin/env bash
# 编译管家程序：先把 profiles/ 和 web/dist 复制进来打包，再编译 ARM64 单文件。
# 用法： bash agent/build.sh [输出路径]   （需要 Go 1.22+；web/dist 要先 npm run build）
set -euo pipefail
cd "$(dirname "$0")"
root=..
rm -rf internal/assets/profiles internal/assets/web internal/assets/tools
cp -r "$root/profiles" internal/assets/profiles
# 导入机型包要用的脚本（管理页「导入机型包」由管家调 python3 跑）
mkdir -p internal/assets/tools && cp "$root/host/models/import-model.py" "$root/host/extract-buildprops.py" internal/assets/tools/
# Android 15/16 GMS 虚拟计步和 Health 服务，仅用于 ARM64。
q1hal="$root/host/sensors/q1-arm64"
(cd "$q1hal" && sha256sum -c SHA256SUMS)
cp "$q1hal/sensors.virtual_steps.so" "$q1hal/q1-health" internal/assets/tools/
# 主音频 HAL 随管家打包。交叉编译机器可以先运行 host/build-audio-hal.sh。
if [ "${PP_AUDIO_PREBUILT:-0}" != 1 ] || [ "${PP_CAMERA_PREBUILT:-0}" != 1 ]; then
    source "$root/host/android-toolchain.sh"
fi
if [ "${PP_AUDIO_PREBUILT:-0}" != 1 ]; then bash "$root/host/build-audio-hal.sh"; fi
for abi in lib lib64; do
    cp "$root/host/audio/out/$abi/audio.primary.default.so" "internal/assets/tools/audio-$abi.so"
done
# 主相机服务的多镜头扩展，使用与音频 HAL 相同的 NDK。
if [ "${PP_CAMERA_PREBUILT:-0}" != 1 ]; then bash "$root/host/multicam/build.sh"; fi
cp "$root/host/multicam/out/libprism_camera.so" internal/assets/tools/
# 伪装档的显卡字符串转接库（安卓库，clang + lld 编；编不了这台机器的管家就不支持伪装档，其余照常）
if [ -n "${PP_NDK:-}" ]; then
    PP_AGENT_LIB_ONLY=1 sh "$root/host/image/glshim/build.sh"
    cp "$root/host/image/glshim/out/arm64/libGLES_pp.so" internal/assets/tools/
elif sh "$root/host/image/glshim/build.sh"; then cp "$root/host/image/glshim/out/arm64/libGLES_pp.so" internal/assets/tools/
else echo "警告：显卡转接库没编出来（要 clang + lld），伪装档机型开机时显卡名不会改" >&2; fi
if sh "$root/host/image/sensorshim/build.sh" >/dev/null 2>&1; then cp "$root/host/image/sensorshim/out/arm64/libsensors_pp.so" internal/assets/tools/
else echo "警告：传感器转接库没编出来（要 clang + lld），传感器清单不会照真机" >&2; fi
if sh "$root/host/image/vkshim/build.sh" >/dev/null 2>&1; then cp "$root/host/image/vkshim/out/arm64/libvulkan_pp.so" internal/assets/tools/
else echo "警告：Vulkan 转接库没编出来（要 clang + lld），伪装档机型的 Vulkan 显卡名不会改" >&2; fi
(cd "$root/host/gmsconfig" && sha256sum -c SHA256SUMS) && cp "$root/host/gmsconfig/gmsconfig.apk" internal/assets/tools/
qa="$root/host/q1-regression"
(cd "$qa" && sha256sum -c SHA256SUMS)
cp "$qa/q1-gles-arm64" "$qa/q1check.apk" "$qa/chart.apk" "$qa/q1-runner.py" "$qa/web_qa.py" "$qa/gpu_watch.py" "$qa/presentation.js" internal/assets/tools/
if [ "${PP_RELEASE:-0}" = 1 ]; then
  sh ./prepare-aurora.sh internal/assets/tools/aurora-play-78.apk
  for item in gmsconfig.apk libGLES_pp.so libsensors_pp.so libvulkan_pp.so libprism_camera.so audio-lib.so audio-lib64.so q1-health sensors.virtual_steps.so chart.apk q1check.apk q1-gles-arm64 q1-runner.py web_qa.py gpu_watch.py presentation.js import-model.py extract-buildprops.py; do
    [ -s "internal/assets/tools/$item" ] || { echo "缺少必需组件 $item" >&2; exit 1; }
  done
  [ -s "$root/web/dist/index.html" ] && grep -q 'assets/' "$root/web/dist/index.html" || { echo "管理页未构建" >&2; exit 1; }
fi
if [ -d "$root/web/dist" ]; then cp -r "$root/web/dist" internal/assets/web; else mkdir -p internal/assets/web && echo '<p>管理页没有编译（web/dist 不存在）</p>' > internal/assets/web/index.html; fi
ver=$(git -C "$root" describe --always --dirty 2>/dev/null || echo dev)
out=${1:-bin/prism-phone-agent}
# 与 Q1 已验证的构建一致。pp_binder 加载完成后才收紧运行时的指针读取限制。
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$ver -X github.com/zhangchedan000/prism-phone/agent/internal/hostguard.strictAfterBinder=on" -o "$out" .
echo "编译完成：$out（$ver）"
