#!/bin/sh
# 手动升级管家（和 selfupdate 同一套步骤）：下载→核对 sha256→解压→看版本→后台换文件重启，失败自动回滚
# 统一走本机管家，复用任务互斥、校验、健康探测和回退逻辑。
set -eu
[ -r /etc/conf.d/prism-phone-agent ] || { echo "请在 Q1 板上执行" >&2; exit 1; }
. /etc/conf.d/prism-phone-agent
: "${PP_TOKEN:?未配置管家访问令牌}"
printf 'header = "Authorization: Bearer %s"\n' "$PP_TOKEN" |
  curl --config - --fail-with-body -sS -m 300 --noproxy '*' -X POST http://127.0.0.1:8099/api/update
echo
echo "已提交升级。请在管理页核对目标版本及健康状态。"
