#!/bin/sh
# Run from a checked-out release. Export only the Android 15/16 store images.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
case "${1:-}" in
 --check) exec python3 -B "$here/store_bundle.py" show ;;
 "") exec python3 -Bu "$here/store_bundle.py" export "${PP_EXPORT_ROOT:-/mmc/pp-dist-candidates}" ;;
 *) echo "用法：sh export-dist.sh [--check]。旧底包单独存放。" >&2; exit 2 ;;
esac
