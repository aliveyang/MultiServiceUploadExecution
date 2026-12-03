#!/usr/bin/env bash
# 开发热重载脚本：
# - DEPLOY_DEV=1：前端直读磁盘 web/static，改完刷新即生效
# - 自动监听 Go 源码变更重编译并重启服务
set -u
cd "$(dirname "$0")"

export DEPLOY_DEV=1
export DEPLOY_NO_OPEN=1
export DEPLOY_NO_TRAY=1
BIN="deploy-dev.exe"

src_mtime() {
  {
    find main.go config deployer logger tray web -name '*.go' -printf '%T@\n' 2>/dev/null
    stat -c '%Y' go.mod go.sum 2>/dev/null
  } | sort -nr | head -n1
}

build() {
  CGO_ENABLED=0 go build -o "${BIN}.new" .
}

PID=""
cleanup() {
  if [[ -n "$PID" ]] && kill -0 "$PID" 2>/dev/null; then
    kill "$PID" 2>/dev/null || true
    sleep 0.3
    kill -9 "$PID" 2>/dev/null || true
  fi
  rm -f "$BIN" "${BIN}.new"
}
trap cleanup EXIT INT TERM

last_mtime=$(src_mtime)
need_start=true
ARGS=("web" "$@")

while true; do
  cur_mtime=$(src_mtime)
  if [[ "$cur_mtime" != "$last_mtime" ]]; then
    last_mtime="$cur_mtime"
    need_start=true
  fi

  if $need_start; then
    need_start=false
    if build; then
      if [[ -n "$PID" ]] && kill -0 "$PID" 2>/dev/null; then
        echo "[dev] 源码变更，重启服务..."
        kill "$PID" 2>/dev/null || true
        sleep 0.3
        kill -9 "$PID" 2>/dev/null || true
        wait "$PID" 2>/dev/null
      fi
      mv -f "${BIN}.new" "$BIN"
      echo "[dev] 启动服务: $BIN ${ARGS[*]}"
      "./$BIN" "${ARGS[@]}" &
      PID=$!
    else
      echo "[dev] 编译失败，修复保存后自动重试"
    fi
  else
    if [[ -n "$PID" ]] && ! kill -0 "$PID" 2>/dev/null; then
      wait "$PID" 2>/dev/null
      echo "[dev] 服务已退出 (exit=$?)，等待变更后重拉"
      PID=""
    fi
  fi
  sleep 1
done
