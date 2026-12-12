ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
mkdir -p .run

load_env() {
  if [ ! -f .env ]; then
    sed "s/^ADMIN_TOKEN=.*/ADMIN_TOKEN=$(openssl rand -hex 24)/" .env.example > .env
    chmod 600 .env
    echo "Created .env with a new admin token."
  fi
  local engine="${ENGINE:-}"
  set -a; . ./.env; set +a
  ENGINE="${engine:-${ENGINE:-chandra}}"
  set -a; . "engines/$ENGINE.env"; set +a
}

# stop_api: ends the API and waits, so it can hand back its job first.
stop_api() {
  running api || return 0
  kill "$(cat .run/api.pid)"
  for _ in $(seq 100); do running api || return 0; sleep 0.2; done
}

# running <name>: true if the process we started under that name is alive.
running() { [ -f ".run/$1.pid" ] && kill -0 "$(cat ".run/$1.pid")" 2>/dev/null; }

wait_for() { # url seconds name
  for _ in $(seq "$2"); do curl -fsS -o /dev/null "$1" 2>/dev/null && return 0; sleep 1; done
  echo "$3 did not become ready. See .run/$3.log"; return 1
}
