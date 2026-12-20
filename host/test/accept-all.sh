#!/bin/sh
# The historical stress driver remains available in Git history only.
# A result directory never authorizes a device operation.
set -eu
if [ -n "${REUSE:-}" ]; then
    test -d "$REUSE" || exit 2
    for file in report.txt run.log; do
        if [ -f "$REUSE/$file" ]; then
            tail -n 100 "$REUSE/$file"
            exit 0
        fi
    done
    echo "没有可读取的历史报告" >&2
    exit 2
fi
echo "旧批量操作已停用。请在管家「商店版验收」中使用标准或完整回归。REUSE 指定的历史目录只读。" >&2
exit 2
