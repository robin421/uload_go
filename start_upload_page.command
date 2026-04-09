#!/bin/zsh
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$SCRIPT_DIR"

URL="http://localhost:8080"
LOG_FILE="$SCRIPT_DIR/upload_go.log"

if lsof -iTCP:8080 -sTCP:LISTEN >/dev/null 2>&1; then
  OLD_PIDS=("${(@f)$(lsof -tiTCP:8080 -sTCP:LISTEN)}")
  if [ ${#OLD_PIDS[@]} -gt 0 ]; then
    kill "${OLD_PIDS[@]}" || true
    sleep 1
    if lsof -iTCP:8080 -sTCP:LISTEN >/dev/null 2>&1; then
      FORCE_PIDS=("${(@f)$(lsof -tiTCP:8080 -sTCP:LISTEN)}")
      if [ ${#FORCE_PIDS[@]} -gt 0 ]; then
        kill -9 "${FORCE_PIDS[@]}" || true
        sleep 1
      fi
    fi
  fi
fi

go build -o "$SCRIPT_DIR/deploy_tool" "$SCRIPT_DIR/main.go"
nohup "$SCRIPT_DIR/deploy_tool" >"$LOG_FILE" 2>&1 &

open "$URL"
