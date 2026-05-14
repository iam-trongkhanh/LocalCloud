#!/usr/bin/env bash
set -euo pipefail

copy_if_missing() {
  local src="$1"
  local dst="$2"
  if [[ ! -f "$dst" ]]; then
    cp "$src" "$dst"
    echo "created $dst from $src"
  fi
}

copy_if_missing apps/api/.env.example apps/api/.env
copy_if_missing apps/web/.env.example apps/web/.env
