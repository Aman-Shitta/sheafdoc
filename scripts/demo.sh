#!/usr/bin/env bash
# A separate copy of the app with its own database, holding only the dummy
# documents in samples/. Use it for demos and screenshots: no customer data can
# appear. Needs scripts/start.sh to have been run (databases and model server).
set -euo pipefail
. "$(dirname "$0")/lib.sh"
load_env
export DATABASE_URL="postgresql://root@127.0.0.1:26277/paperlane_demo?sslmode=disable" MONGO_DB=paperlane_demo
export LISTEN_ADDR=127.0.0.1:8702 PUBLIC_URL=http://127.0.0.1:8702 STATEMENT_TTL_HOURS=2160 RESULT_TTL_HOURS=2160
base="http://$LISTEN_ADDR"

if running demo; then kill "$(cat .run/demo.pid)"; while running demo; do sleep 0.2; done; fi
[ "${1:-}" = stop ] && exit 0
go build -o bin/paperlane-demo ./cmd/paperlane
nohup ./bin/paperlane-demo > .run/demo.log 2>&1 &
echo $! > .run/demo.pid
wait_for "$base/health" 60 demo

if [ ! -s .run/demo.key ]; then
  # Not new-customer.sh: it reloads .env and would create the account on the main app.
  admin() { curl -fsS -H "Authorization: Bearer $ADMIN_TOKEN" "$base/admin/v1$1" -d "$2"; }
  field() { sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p"; }
  id=$(admin /accounts '{"name":"Demo Company"}' | field id)
  admin "/accounts/$id/keys" '{"name":"demo"}' | field api_key > .run/demo.key
  chmod 600 .run/demo.key
fi
key="$(cat .run/demo.key)"
send() { curl -fsS -o /dev/null -H "X-API-Key: $key" "$@"; }
if [ "$(curl -fsS -H "X-API-Key: $key" "$base/api/v1/requests")" = '{"requests":[]}' ]; then
  send -F file=@samples/bank-statement.png "$base/api/v1/statements"
  for t in lab_report:lab-report invoice:invoice receipt:receipt payslip:payslip; do
    send -F "type=${t%%:*}" -F "file=@samples/${t##*:}.png" "$base/api/v1/records"
  done
  echo "Loading five sample documents; give the model a few minutes."
fi
echo "Demo:  $base/#key=$key"
echo "Stop:  scripts/demo.sh stop"
