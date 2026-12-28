#!/bin/sh
set -eu

PORT="${RPKG_ADMIN_PORT:-9118}"
LISTEN="127.0.0.1:${PORT}"
BIN="${RPKG_RUNTIME_DIR:-/tmp/zteplus-easytier}/easytier-ui"

if [ ! -x "$BIN" ]; then
  echo "easytier: 服务尚未运行，请先启动插件" >&2
  exit 1
fi
exec "$BIN" --status --listen "${LISTEN}"