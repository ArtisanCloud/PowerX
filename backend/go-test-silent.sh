#!/usr/bin/env bash
# 继承调用方的测试环境。并发任务不共用日志，保留失败状态和错误输出。
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
"${GO:-go}" test -mod=readonly -count=1 "$@" ./... | awk '
  /^ok[[:space:]]/ { passed++ }
  /^FAIL[[:space:]]/ { failed++ }
  !/^\?[[:space:]].*\[no test files\]$/ { print }
  END { printf "Go 测试包通过 %d，失败 %d\n", passed, failed }
'
