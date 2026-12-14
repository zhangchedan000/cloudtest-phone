#!/usr/bin/env bash
# 由管家、音频和相机构建脚本 source，给三个入口提供相同的 Android 工具链。
prepare_android_toolchain() {
    local version=android-ndk-r27c sha1=090e8083a715fdb1a3e402d0763c388abb03fb4e
    local prefix=toolchains/llvm/prebuilt/linux-x86_64 tc tmp
    export PP_NDK="${PP_NDK:-$HOME/.cache/ndk/$version}"
    PP_NDK=$(realpath -m "$PP_NDK")
    tc="$PP_NDK/$prefix"
    local need_compiler=0
    if ! command -v clang >/dev/null || ! command -v clang++ >/dev/null || ! command -v ld.lld >/dev/null; then
        need_compiler=1
    fi
    if [[ ! -d "$tc/sysroot" || ! -d "$tc/lib/clang" ]] ||
       { (( need_compiler )) && [[ ! -x "$tc/bin/clang++" || ! -x "$tc/bin/ld.lld" ]]; }; then
        mkdir -p "$PP_NDK"
        tmp=$(mktemp -d "$PP_NDK/.install.XXXXXXXX")
        (
            trap 'rm -rf "$tmp"' EXIT
            curl --retry 3 -fsSL -o "$tmp/ndk.zip" "https://dl.google.com/android/repository/$version-linux.zip"
            echo "$sha1  $tmp/ndk.zip" | sha1sum -c -
            unzip -qo "$tmp/ndk.zip" "$version/$prefix/*" -d "$tmp"
            mkdir -p "$PP_NDK/toolchains/llvm/prebuilt"
            cp -a "$tmp/$version/$prefix" "$PP_NDK/toolchains/llvm/prebuilt/"
        )
    fi
    # Ubuntu 的 CI 镜像可能有 clang 但没有 ld.lld，此时一起用 NDK 的编译器和链接器。
    if (( need_compiler )); then
        export PATH="$tc/bin:$PATH"
    fi
    local tool
    for tool in clang clang++ ld.lld; do
        command -v "$tool" >/dev/null || { echo "缺少 $tool，请安装 clang、lld 或指定完整的 PP_NDK" >&2; return 1; }
    done
}
prepare_android_toolchain
