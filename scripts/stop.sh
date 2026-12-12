#!/usr/bin/env bash
# Stops only the processes start.sh launched. Data is kept.
. "$(dirname "$0")/lib.sh"
if running api; then stop_api && echo "stopped api"; fi
if running llama; then kill "$(cat .run/llama.pid)" && echo "stopped llama"; fi
rm -f .run/api.pid .run/llama.pid
docker compose stop >/dev/null 2>&1 && echo "stopped databases"
