#!/bin/sh
# Stage the signed Play-only update. The shared APK is also used by non-Play images.
set -eu
umask 077
data=${1:-/mmc/pp-data}
src=${2:-}
cert=5c83c7672b929955dc0a1db89a5e6ae4389e2eae7ec939956041694e5815f532
old=fd9c75d90d0f4a7c132b9b4a5a2cf1992a45e03b8d8ff988b7dcfbc0db2c4d11
new=83ead2873f1615e4ac87eafcba80dfb3f8c3969849f05faf1bcebeb9c1be2267
base="$data/preinstall/AuroraStore.apk"
dir="$data/preinstall-store"
dest="$dir/AuroraStore.apk"
hash() { sha256sum "$1" | cut -d' ' -f1; }
verify_apk() {
  if command -v apksigner >/dev/null 2>&1; then
    sig=$(apksigner verify --print-certs "$1")
  else
    sig=$(java -jar "${APKSIGNER_JAR:-/mmc/pp-build/tools/apksigner.jar}" verify --print-certs "$1")
  fi
  test "$(printf '%s\n' "$sig" | sed -n 's/^Signer #[0-9]* certificate SHA-256 digest: //p')" = "$cert"
}
test -f "$base" && test ! -L "$base" && test "$(hash "$base")" = "$old" || {
  echo 'Shared package missing or customized. No changes.' >&2
  exit 1
}
test ! -L "$dir"
mkdir -p "$dir"
test ! -L "$dest"
if test -e "$dest"; then
  test -f "$dest" && test "$(hash "$dest")" = "$new" || exit 1
  verify_apk "$dest"
  echo 'Already staged 4.8.6'
  exit 0
fi
tmp=$(mktemp "$dir/.aurora.XXXXXX")
trap 'rm -f "$tmp"' EXIT
if test -n "$src"; then
  cp "$src" "$tmp"
else
  curl -fsSL --proto '=https' --proto-redir '=https' --max-time 90 \
    https://f-droid.org/repo/com.aurora.store_78.apk -o "$tmp"
fi
test "$(hash "$tmp")" = "$new"
verify_apk "$base"
verify_apk "$tmp"
chmod 0644 "$tmp"
ln "$tmp" "$dest"
echo 'Verified and staged Aurora Store 4.8.6 for Play images'
