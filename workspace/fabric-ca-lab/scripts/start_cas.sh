#!/usr/bin/env bash
# Start the local CA hierarchy in dependency order without deleting state.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
TLS_ROOT="$ROOT/ca/tls-ca/ca-cert.pem"
mkdir -p logs run

start_one() {
  local name="$1" home="$2" port="$3" trust="$4"
  if [[ ! -s "$home/fabric-ca-server-config.yaml" ]]; then
    echo "Missing configuration: $home/fabric-ca-server-config.yaml" >&2; exit 1
  fi
  if ! ss -ltn 2>/dev/null | grep -q ":${port} "; then
    FABRIC_CA_SERVER_HOME="$ROOT/$home" nohup "$ROOT/bin/fabric-ca-server" start --address 127.0.0.1 \
      >"$ROOT/logs/${name}.log" 2>&1 </dev/null &
    echo $! >"$ROOT/run/${name}.pid"
  fi
  for _ in $(seq 1 45); do
    if [[ -s "$trust" ]] && timeout 2 openssl s_client -connect "127.0.0.1:${port}" \
      -CAfile "$trust" -verify_hostname localhost -verify_return_error </dev/null >/dev/null 2>&1; then
      echo "$name ready on 127.0.0.1:$port"
      return
    fi
    sleep 1
  done
  echo "$name did not become TLS-ready; recent log:" >&2
  tail -n 40 "$ROOT/logs/${name}.log" >&2 || true
  exit 1
}

start_one tls-ca ca/tls-ca 7054 "$ROOT/ca/tls-ca/ca-cert.pem"
start_one central-ca ca/central-ca 7055 "$TLS_ROOT"
start_one org1-ica ca/org1-intermediate 7056 "$TLS_ROOT"
start_one org2-ica ca/org2-intermediate 7057 "$TLS_ROOT"
