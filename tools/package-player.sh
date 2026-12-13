#!/bin/sh
# 默认交付普通玩家程序，显式指定 --bench 才构建旁路发生器。
set -eu
program=txbot
if [ "${1:-}" = --bench ]; then
  program=txbench
  shift
fi
out=${1:?用法: package-player.sh [--bench] <新二进制路径>}
if [ "$#" -ne 1 ] || [ -e "$out" ] || [ -L "$out" ]; then
  echo "需要一个尚不存在的输出文件路径" >&2
  exit 2
fi
mkdir -p "$(dirname "$out")"
out=$(cd "$(dirname "$out")" && pwd)/$(basename "$out")
tmp=$(mktemp -d "$(dirname "$out")/.player.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
cd "$(dirname "$0")/.."
CGO_ENABLED=0 "${GO_BIN:-go}" build -trimpath -o "$tmp/$program" "./cmd/$program"
ln "$tmp/$program" "$out"
