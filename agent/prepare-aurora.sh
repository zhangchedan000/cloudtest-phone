#!/bin/sh
# Release input only. The board need not reach F-Droid or install Java.
set -eu
dest=$1
expected=83ead2873f1615e4ac87eafcba80dfb3f8c3969849f05faf1bcebeb9c1be2267
tmp=$(mktemp "$dest.XXXXXX")
trap 'rm -f "$tmp"' EXIT
verify() { test "$(sha256sum "$tmp" | cut -d' ' -f1)" = "$expected"; }
if test -n "${PP_AURORA_APK:-}"; then
    cp "$PP_AURORA_APK" "$tmp"
else
    for mirror in https://f-droid.org/repo https://mirrors.tuna.tsinghua.edu.cn/fdroid/repo https://f-droid.org/archive; do
        if curl -fsSL --proto '=https' --proto-redir '=https' --max-time 60 \
            "$mirror/com.aurora.store_78.apk" -o "$tmp" && verify; then break; fi
    done
fi
verify || { echo 'Aurora 4.8.6 缺失或摘要不符，停止构建' >&2; exit 1; }
mv "$tmp" "$dest"
