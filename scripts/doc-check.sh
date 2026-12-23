#!/usr/bin/env bash
# G1 文档结构门禁（DOCUMENT.md §8.2）。
# 先跑门禁自测（临时夹具，不以真实仓库为可变夹具），再对当前检出执行结构检查。
# 工作目录任意；缺 Go 工具链即失败，不视为通过。
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

go test ./scripts/doccheck
go run ./scripts/doccheck -root "$root" -manifest docs/MANIFEST.json
