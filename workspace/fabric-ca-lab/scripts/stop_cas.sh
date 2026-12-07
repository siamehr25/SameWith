#!/usr/bin/env bash
# Stop the local CA hierarchy in reverse dependency order; preserve all state.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
for name in org2-ica org1-ica central-ca tls-ca; do
  pidfile="$ROOT/run/${name}.pid"
  [[ -f "$pidfile" ]] || continue
  pid="$(cat "$pidfile")"
  if [[ "$pid" =~ ^[0-9]+$ ]] && ps -p "$pid" -o args= 2>/dev/null | grep -q 'fabric-ca-server start'; then
    kill -TERM "$pid"
    for _ in $(seq 1 20); do
      if ! kill -0 "$pid" 2>/dev/null; then break; fi
      sleep 1
    done
  fi
  rm -f "$pidfile"
  echo "$name stopped (CA database and certificates preserved)."
done
