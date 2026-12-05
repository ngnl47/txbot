#!/bin/sh
# 只交付普通玩家程序，临时文件与目标同盘，已有文件不被覆盖。
set -eu
out=${1:?用法: package-player.sh <新二进制路径>}
if [ "$#" -ne 1 ] || [ -e "$out" ] || [ -L "$out" ]; then
  echo "需要一个尚不存在的输出文件路径" >&2
  exit 2
fi
mkdir -p "$(dirname "$out")"
out=$(cd "$(dirname "$out")" && pwd)/$(basename "$out")
tmp=$(mktemp -d "$(dirname "$out")/.player.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
cd "$(dirname "$0")/.."
CGO_ENABLED=0 "${GO_BIN:-go}" build -trimpath -o "$tmp/txbot" ./cmd/txbot
ln "$tmp/txbot" "$out"
