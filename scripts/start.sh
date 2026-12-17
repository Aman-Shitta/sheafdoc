#!/usr/bin/env bash
# Starts databases, the model server and the API, then prints a ready-to-use URL.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
load_env

for t in docker go bun llama-server pdftoppm curl openssl; do
  command -v "$t" >/dev/null || { echo "Missing: $t"; exit 1; }
done

echo "1/4 databases";    docker compose up -d --wait cockroach mongo >/dev/null 2>&1 || { echo "Is Docker running?"; exit 1; }

echo "2/4 model server ($ENGINE)"
# Switching engines restarts the model server we started earlier.
if running llama && [ "$(cat .run/llama.engine 2>/dev/null)" != "$ENGINE" ]; then
  stop_api
  kill "$(cat .run/llama.pid)"; while running llama; do sleep 1; done
fi
if ! running llama; then
  if curl -fsS -o /dev/null "http://127.0.0.1:$LLAMA_PORT/health" 2>/dev/null; then
    echo "Port $LLAMA_PORT is already used by another server. Stop it or change LLAMA_PORT."; exit 1
  fi
  # shellcheck disable=SC2086
  nohup llama-server $LLAMA_ARGS --alias "$LLM_MODEL" --host 127.0.0.1 --port "$LLAMA_PORT" \
    --parallel "$PAGE_CONCURRENCY" -c $((PAGE_CONCURRENCY * LLAMA_CTX_PER_SLOT)) --no-webui > .run/llama.log 2>&1 &
  echo $! > .run/llama.pid
  echo "$ENGINE" > .run/llama.engine
fi
wait_for "http://127.0.0.1:$LLAMA_PORT/health" 900 llama
if [ "$ENGINE_KIND" = regions ]; then
  if ! running layout; then
    "$LAYOUT_PYTHON" -c 'import torch, transformers, PIL' 2>/dev/null || {
      echo "The layout model needs Python packages: $LAYOUT_PYTHON -m pip install -r services/layout/requirements.txt"; exit 1; }
    LAYOUT_PORT="$LAYOUT_PORT" nohup "$LAYOUT_PYTHON" services/layout/server.py > .run/layout.log 2>&1 &
    echo $! > .run/layout.pid
  fi
  wait_for "http://127.0.0.1:$LAYOUT_PORT/health" 300 layout
fi

# Search by meaning needs an embedding model. Without one, search uses keywords.
EMBED_GGUF="${EMBED_GGUF:-models/bge-m3-q8_0.gguf}"
if [ -z "${EMBED_BASE_URL:-}" ] && [ -f "$EMBED_GGUF" ]; then
  EMBED_PORT="${EMBED_PORT:-8090}"
  if ! running embed; then
    nohup llama-server -m "$EMBED_GGUF" --embedding --host 127.0.0.1 --port "$EMBED_PORT" \
      --parallel 1 -c 8192 -b 8192 -ub 8192 --no-webui > .run/embed.log 2>&1 &
    echo $! > .run/embed.pid
  fi
  wait_for "http://127.0.0.1:$EMBED_PORT/health" 120 embed
  export EMBED_BASE_URL="http://127.0.0.1:$EMBED_PORT/v1"
fi

echo "3/4 build"
if [ -f web/package.json ]; then
  (cd web && bun install --silent && bun run build >/dev/null)
  rm -rf internal/webui/dist/assets internal/webui/dist/index.html
  cp -R web/dist/. internal/webui/dist/
else
  echo "    web/ not found: building the API without the web app. Clone paperlane-web into web/ to include it."
fi
go build -o bin/paperlane ./cmd/paperlane

echo "4/4 API"
stop_api
nohup ./bin/paperlane > .run/api.log 2>&1 &
echo $! > .run/api.pid
base="http://$LISTEN_ADDR"
wait_for "$base/health" 60 api

if [ ! -s .run/local.key ]; then ./scripts/new-customer.sh local 0 | sed -n 's/^API key: //p' > .run/local.key; chmod 600 .run/local.key; fi
echo
echo "Ready:  $base/#key=$(cat .run/local.key)"
echo "Stop:   scripts/stop.sh"
