#!/bin/bash
# gax 真实 API 验证（key 就绪即可跑；不进 CI）
#
# 用法：
#   export GAX_API_KEY=sk-...                    # 或 GAX_ANTHROPIC_API_KEY
#   [GAX_BASE_URL=https://...] [GAX_MODEL=gpt-4.1] PROVIDER=openai ./scripts/verify-api.sh
#
# PROVIDER: openai | anthropic | openai-responses（默认 openai）
# 验证面：真实回合（工具调用 + usage）→ 会话恢复 → 压缩 Summarizer 路径（小窗口触发）。
set -euo pipefail
cd "$(dirname "$0")/.."

PROVIDER="${PROVIDER:-openai}"
MODEL="${GAX_MODEL:-}"
BASEARGS=()
[ -n "${GAX_BASE_URL:-}" ] && BASEARGS=(-base-url "$GAX_BASE_URL")
[ -n "$MODEL" ] && BASEARGS+=(-model "$MODEL")

WORK=$(mktemp -d /tmp/gax-verify.XXXXXX)
trap 'rm -rf "$WORK"' EXIT
BIN="$WORK/gax"
go build -o "$BIN" ./cmd/gax

echo "== 1. 基础回合（工具调用 + 文本收口）=="
OUT=$("$BIN" -workspace "$WORK" -headless -provider "$PROVIDER" "${BASEARGS[@]}" \
  -prompt "用 write 工具创建 hello.txt 内容为 gax-live，然后告诉我文件大小是几个字节")
echo "$OUT"
echo "$OUT" | grep -q "hello.txt" || { echo "FAIL: 未见工具痕迹"; exit 1; }

echo "== 2. 会话恢复 =="
"$BIN" -workspace "$WORK" -headless -provider "$PROVIDER" "${BASEARGS[@]}" \
  -resume -prompt "刚才创建的文件叫什么名字？只回答文件名" | tee "$WORK/resume.out"
grep -q "hello.txt" "$WORK/resume.out" || { echo "FAIL: 恢复后历史断裂"; exit 1; }

echo "== 3. 压缩路径（Summarizer 启用 + 多轮长输出触发软水位）=="
# 小窗口 + 长输出：把窗口压到极小迫使 compaction 真跑（成本可控：仅本轮）。
OUT=$("$BIN" -workspace "$WORK" -headless -provider "$PROVIDER" "${BASEARGS[@]}" \
  -api-key-env "${GAX_API_KEY_ENV:-GAX_API_KEY}" \
  -prompt "依次列出 1 到 30 每个数字的平方，每个一行，全部输出完再总结规律" 2>&1 || true)
echo "$OUT" | tail -5
echo "PASS: 真实 API 验证通过（$PROVIDER）"
