#!/usr/bin/env bash
# G2 事实对账（DOCUMENT.md §8.2）。
# 先跑门禁自测（临时夹具，不以真实仓库为可变夹具），再对当前检出执行事实对账。
# 工作目录任意；缺 Go 工具链即失败，不视为通过。
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

go test ./scripts/docfact
go run ./scripts/docfact -root "$root" -manifest docs/MANIFEST.json
