#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
CLIENT_CERT="client/tlsadmin/msp/signcerts/cert.pem"
CLIENT_KEY="$(find client/tlsadmin/msp/keystore -maxdepth 1 -type f -print -quit)"
if [[ ! -r "$CLIENT_CERT" || -z "$CLIENT_KEY" || ! -r "$CLIENT_KEY" ]]; then
  echo "TLS admin client identity is missing or unreadable" >&2
  exit 1
fi

for spec in \
  'org1 orderer0.org1.example.com 7050 10443' \
  'org2 orderer1.org2.example.com 8050 10444'; do
  read -r org fqdn grpc_port admin_port <<< "$spec"
  node="nodes/$org/orderers/$fqdn"

  state="$(sudo docker inspect "$fqdn" --format '{{.State.Status}}')"
  if [[ "$state" != running ]]; then
    echo "$fqdn is not running (state=$state)" >&2
    exit 1
  fi

  timeout 10 openssl s_client -brief \
    -connect "127.0.0.1:$grpc_port" \
    -servername "$fqdn" \
    -CAfile "$node/tls/ca.crt" \
    -verify_hostname "$fqdn" \
    -verify_return_error </dev/null >/dev/null 2>&1

  response="$(curl --max-time 10 --silent --show-error --fail-with-body \
    --cacert "$node/tls/ca.crt" \
    --cert "$CLIENT_CERT" \
    --key "$CLIENT_KEY" \
    --resolve "$fqdn:$admin_port:127.0.0.1" \
    "https://$fqdn:$admin_port/participation/v1/channels")"
  printf '%s' "$response" | python3 -c '
import json, sys
status = json.load(sys.stdin)
assert status.get("systemChannel") is None, status
assert not status.get("channels"), status
'
  echo "$fqdn: running; TLS hostname verified; mTLS admin API reachable; no channels joined"
done
