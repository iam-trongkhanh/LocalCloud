#!/usr/bin/env bash
set -euo pipefail

fail=0
check() {
  local name="$1"
  shift
  if "$@" >/tmp/localcloud-doctor.out 2>&1; then
    echo "ok   $name"
  else
    echo "fail $name: $(cat /tmp/localcloud-doctor.out)"
    fail=1
  fi
}

check "Docker" docker --version
check "Docker Compose" docker compose version
check "Node.js" node --version
check "pnpm" pnpm --version

if command -v go >/dev/null 2>&1; then
  version="$(go version | awk '{print $3}' | sed 's/go//')"
  major="${version%%.*}"
  rest="${version#*.}"
  minor="${rest%%.*}"
  if (( major > 1 || (major == 1 && minor >= 23) )); then
    echo "ok   Go $version"
  else
    echo "fail Go: need 1.23+, found $version"
    fail=1
  fi
else
  echo "fail Go: go not found; install Go 1.23+ or use Docker targets for build/test"
  fail=1
fi

node_major="$(node --version | sed 's/v//' | cut -d. -f1)"
if (( node_major >= 22 )); then
  echo "ok   Node.js major >= 22"
else
  echo "fail Node.js: need 22+, found $(node --version)"
  fail=1
fi

bash infra/scripts/ensure-env.sh

for port in 5432 8080 5173; do
  if lsof -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "warn port $port is already in use"
  else
    echo "ok   port $port available"
  fi
done

exit "$fail"
