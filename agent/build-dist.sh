#!/usr/bin/env bash
# 打给板子用的管家安装包：编译管理页 + ARM64 管家 → tools/dist/prism-phone-agent-arm64.gz 和 .sha256
# （板子 host/board/install.sh 下载后按 .sha256 校验）。
# 用法：先提交代码，再 bash agent/build-dist.sh，然后 git add -f tools/dist/prism-phone-agent-arm64.gz* 再提交一次（启用签名后 .sig 也在里面）
# （tools/dist 在 .gitignore 里，所以要 -f；先提交代码再打包，版本号才是干净的提交号、不带 -dirty）。
set -euo pipefail
cd "$(dirname "$0")/.."
ver=$(git describe --always --dirty 2>/dev/null || echo dev)   # 先取（后面会改 tools/dist，再取就带 -dirty）
case "$ver" in dev|*-dirty) echo "正式包需要干净的提交" >&2; exit 1 ;; esac
test -z "$(git status --porcelain --untracked-files=normal)" || { echo "有未提交文件" >&2; exit 1; }
export PP_RELEASE=1
(cd web && npm ci --silent && npm run build >/dev/null)
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
bash agent/build.sh "$tmp"
mkdir -p tools/dist
(cd agent/internal/assets && find tools profiles web -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum) > tools/dist/prism-phone-agent-arm64.assets.sha256
gzip -9 -n -c "$tmp" > tools/dist/prism-phone-agent-arm64.gz
(cd tools/dist && sha256sum prism-phone-agent-arm64.gz > prism-phone-agent-arm64.gz.sha256)
# 签名（见 agent/tools/ppsign）：私钥默认在 ~/.prism-phone/update-sign.key，可用 PP_SIGN_KEY 指定。
# 程序里编了公钥（update-signing.pub 不空）却没有私钥 → 不出包：没签名的包，装了签名版的板子会拒绝升级。
key=${PP_SIGN_KEY:-$HOME/.prism-phone/update-sign.key}
if [ -f "$key" ]; then
  (cd agent && go run ./tools/ppsign sign "$key" ../tools/dist/prism-phone-agent-arm64.gz) > tools/dist/prism-phone-agent-arm64.gz.sig
  (cd agent && go run ./tools/ppsign verify internal/selfupdate/update-signing.pub ../tools/dist/prism-phone-agent-arm64.gz ../tools/dist/prism-phone-agent-arm64.gz.sig) \
    || { rm -f tools/dist/prism-phone-agent-arm64.gz.sig; echo "私钥和程序里的公钥对不上，没出包" >&2; exit 1; }
  echo "已签名：tools/dist/prism-phone-agent-arm64.gz.sig"
elif [ -s agent/internal/selfupdate/update-signing.pub ]; then
  echo "程序要求升级包签名，但没找到私钥 $key（PP_SIGN_KEY 可指定），没出包" >&2
  exit 1
else
  rm -f tools/dist/prism-phone-agent-arm64.gz.sig
  echo "注意：还没启用升级签名（见 agent/tools/ppsign），只有 SHA256 校验"
fi
# 版本号文件（在线升级比对用）：和烤进程序的版本号同一个来源（以前手写，忘了就显示旧版本）
echo "$ver" > tools/dist/prism-phone-agent-arm64.version
echo "已生成 tools/dist/prism-phone-agent-arm64.gz（$(cat tools/dist/prism-phone-agent-arm64.gz.sha256 | cut -c1-16)…）"
