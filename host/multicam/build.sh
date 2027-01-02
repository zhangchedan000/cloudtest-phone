#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p out
# Link against platform libc++, JsonCpp and the matching emulator HWL from
# the image. These empty link-time sonames are never packaged.
source ../android-toolchain.sh
tc="$PP_NDK/toolchains/llvm/prebuilt/linux-x86_64"
# CI may use the system clang++ with only the Android sysroot and runtime installed.
resdir=$(ls -d "$tc"/lib/clang/*/ | sort -V | tail -1)
cc=(clang++ --target=aarch64-linux-android35 --sysroot="$tc/sysroot" -resource-dir "${resdir%/}" -std=c++17 -Iinclude -O2 -fPIC -fno-exceptions -fno-rtti -nostdlib++ -fuse-ld=lld -rtlib=compiler-rt -unwindlib=libunwind)
# Build the provider and standalone HAL checks with Android platform libc++.
for lib in libc++ libjsoncpp libprism_camera_base libgooglecamerahal libgooglecamerahalutils; do
  "${cc[@]}" -shared -nostdlib -Wl,-soname,"$lib.so" -x c++ /dev/null -o "out/$lib.so"
done
# CameraProvider closes its HWL before destroying the provider instance. Keep its vtable mapped.
"${cc[@]}" -shared -s -Wl,-z,nodelete -Wl,-soname,libprism_camera.so -Wl,-z,undefs -Wl,--no-as-needed \
  provider.cpp out/libprism_camera_base.so out/libjsoncpp.so out/libc++.so -llog -o out/libprism_camera.so
"${cc[@]}" -s test.cpp -Wl,--no-as-needed out/libc++.so -ldl -Wl,--unresolved-symbols=ignore-all -o out/test-camera
"${cc[@]}" -s verify.cpp -Wl,--no-as-needed out/libc++.so out/libgooglecamerahal.so out/libgooglecamerahalutils.so -Wl,--unresolved-symbols=ignore-all -o out/verify-camera
