#!/usr/bin/env bash
# Runs the end-to-end tests in e2e/ against a real Meadowboard server.
#
# Builds the server at the commit or tag pinned in e2e/SERVER_VERSION
# (cached in .e2e/), starts PostgreSQL in Docker, and runs the tests. Set
# MEADOWBOARD_SERVER_BIN to use a server binary you built yourself, and
# MEADOWBOARD_E2E_CONTROL_URL and MEADOWBOARD_E2E_WORKSPACE_URL to use
# empty databases of your own instead of Docker. Arguments go to go test.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ref="$(tr -d '[:space:]' < "$root/e2e/SERVER_VERSION")"
cache="$root/.e2e"

if [[ ! "$ref" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "e2e/SERVER_VERSION holds an invalid ref: $ref" >&2
  exit 1
fi

if [[ -z "${MEADOWBOARD_SERVER_BIN:-}" ]]; then
  bin="$cache/meadowboard-$ref"
  if [[ ! -x "$bin" ]]; then
    src="$(mktemp -d)"
    trap 'rm -rf -- "${src:?}"' EXIT
    echo "Building meadowboard/server at $ref"
    curl -fsSL --retry 3 "https://codeload.github.com/meadowboard/server/tar.gz/$ref" | tar -xz -C "$src"
    mkdir -p "$cache"
    (cd "$src"/*/ && CGO_ENABLED=0 go build -trimpath -o "$bin" ./cmd/meadowboard)
  fi
  export MEADOWBOARD_SERVER_BIN="$bin"
fi

if [[ -z "${MEADOWBOARD_E2E_CONTROL_URL:-}" ]]; then
  image="${MEADOWBOARD_E2E_PG_IMAGE:-postgres:19}"
  container="$(docker run -d --rm -e POSTGRES_USER=meadowboard -e POSTGRES_PASSWORD=e2e \
    -e POSTGRES_DB=control -p 127.0.0.1::5432 "$image")"
  cleanup_pg() { docker rm -f "$container" >/dev/null; }
  trap 'cleanup_pg; rm -rf -- "${src:-/nonexistent}"' EXIT
  for _ in $(seq 1 60); do
    # The image restarts PostgreSQL once after its first setup, so wait
    # for the final server rather than the setup one.
    if docker exec "$container" pg_isready -q -h 127.0.0.1 -U meadowboard -d control 2>/dev/null &&
      docker logs "$container" 2>&1 | grep -q 'PostgreSQL init process complete'; then
      break
    fi
    sleep 1
  done
  docker exec "$container" psql -q -h 127.0.0.1 -U meadowboard -d control -c 'CREATE DATABASE workspace' -c 'CREATE DATABASE app'
  port="$(docker port "$container" 5432/tcp | head -n1 | sed 's/.*://')"
  db="postgres://meadowboard:e2e@127.0.0.1:$port"
  export MEADOWBOARD_E2E_CONTROL_URL="$db/control?sslmode=disable"
  export MEADOWBOARD_E2E_WORKSPACE_URL="$db/workspace?sslmode=disable"
  export MEADOWBOARD_E2E_APP_URL="$db/app?sslmode=disable"
fi

cd "$root"
go test -count=1 "$@" ./e2e/
