#!/bin/sh
# Build on arm64 Linux, or set CC=aarch64-linux-gnu-gcc. Only the PIE is shipped.
set -eu
cd "$(dirname "$0")"
cc=${CC:-gcc}
case "$("$cc" -dumpmachine)" in aarch64-*) ;; *) echo "arm64 compiler required" >&2; exit 1;; esac
dir=$(mktemp -d)
trap 'rm -f "$dir/libEGL.so" "$dir/libGLESv2.so" "$dir/libc.so"; rmdir "$dir"' EXIT
# Link-only symbol lists. Android supplies all functions at runtime.
for lib in EGL GLESv2 c; do
 case "$lib" in EGL) pattern=egl;; GLESv2) pattern=gl;; c) pattern='(printf|exit)';; esac
 sed -nE "s/^extern .*[^a-zA-Z]($pattern[a-zA-Z0-9]*)\\(.*/void \\1(void) {}/p" standalone.c |
  "$cc" -x c - -fno-builtin -nostdlib -shared -Wl,-soname,lib"$lib".so -o "$dir/lib$lib.so"
done
"$cc" -O2 -Wall -Werror -ffixed-x18 -fPIE -pie -fno-builtin -nostdlib -Wl,-e,_start \
 -Wl,--dynamic-linker=/system/bin/linker64,-z,noexecstack,-z,now,-z,relro,-z,max-page-size=16384 \
 -Wl,--build-id=none -s standalone.c -L"$dir" -lEGL -lGLESv2 -lc -o q1-gles-arm64
sha256sum q1-gles-arm64
