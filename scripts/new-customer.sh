#!/usr/bin/env bash
# Usage: new-customer.sh <name> [monthly page limit, 0 = unlimited]
set -euo pipefail
. "$(dirname "$0")/lib.sh"
load_env
name="${1:?usage: new-customer.sh <name> [monthly_page_limit]}"
[[ "$name" =~ ^[A-Za-z0-9\ ._-]{1,100}$ ]] || { echo "Name: letters, digits, space . _ - only"; exit 1; }
limit="${2:-0}"
base="http://$LISTEN_ADDR/admin/v1"
auth() { printf 'header = "Authorization: Bearer %s"\n' "$ADMIN_TOKEN"; } # keeps the token out of ps
field() { sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p"; }
id=$(auth | curl -fsS -K - "$base/accounts" -d "{\"name\":\"$name\",\"monthly_page_limit\":$limit}" | field id)
key=$(auth | curl -fsS -K - "$base/accounts/$id/keys" -d '{"name":"default"}' | field api_key)
echo "Account: $id"
echo "API key: $key"
