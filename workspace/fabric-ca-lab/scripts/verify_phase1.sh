#!/usr/bin/env bash
# Verify the completed local CA hierarchy and phase-1 identities.
set -euo pipefail
umask 077
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
TLS_ROOT="$ROOT/ca/tls-ca/ca-cert.pem"
CENTRAL_ROOT="$ROOT/ca/central-ca/ca-cert.pem"

assert_keypair() {
  local cert="$1" key="$2" a b
  a="$(mktemp)"; b="$(mktemp)"
  openssl x509 -in "$cert" -pubkey -noout | openssl pkey -pubin -outform DER >"$a"
  openssl pkey -in "$key" -pubout -outform DER >"$b"
  cmp -s "$a" "$b"
  rm -f "$a" "$b"
}
verify_enrollment() {
  local org="$1" id="$2" out="$3" role="$4" issuer cert key subject
  issuer="$ROOT/ca/${org}-intermediate/ca-cert.pem"
  cert="$ROOT/$out/msp/signcerts/cert.pem"
  key="$(find "$ROOT/$out/msp/keystore" -maxdepth 1 -type f -print -quit)"
  test -s "$cert" && test -n "$key"
  openssl verify -CAfile "$CENTRAL_ROOT" -untrusted "$issuer" "$cert" >/dev/null
  subject="$(openssl x509 -in "$cert" -noout -subject -nameopt RFC2253)"
  [[ "$subject" == *"OU=${role}"* ]] || { echo "Wrong OU for $id" >&2; exit 1; }
  assert_keypair "$cert" "$key"
  test -s "$ROOT/$out/msp/config.yaml"
  test "$(grep -Fc "Certificate: intermediatecerts/${org}-ica.pem" "$ROOT/$out/msp/config.yaml")" -eq 4
  test -s "$ROOT/$out/msp/cacerts/central-ca.pem"
  test -s "$ROOT/$out/msp/intermediatecerts/${org}-ica.pem"
  test -s "$ROOT/$out/msp/tlscacerts/tls-ca.pem"
}
verify_tls_node() {
  local id="$1" fqdn="$2" out="$3" cert key
  cert="$ROOT/$out/tls/server.crt"
  key="$ROOT/$out/tls/server.key"
  openssl verify -CAfile "$TLS_ROOT" -verify_hostname "$fqdn" "$cert" >/dev/null
  assert_keypair "$cert" "$key"
  test -s "$ROOT/$out/tls/ca.crt"
}

# Services must be reachable on loopback only.
for item in 'tls-ca 7054' 'central-ca 7055' 'org1-ica 7056' 'org2-ica 7057'; do
  read -r name port <<<"$item"
  timeout 3 openssl s_client -connect "127.0.0.1:$port" -CAfile "$TLS_ROOT" \
    -verify_hostname localhost -verify_return_error </dev/null >/dev/null 2>&1
  echo "PASS CA TLS endpoint: $name ($port)"
done
openssl verify -CAfile "$CENTRAL_ROOT" "$CENTRAL_ROOT" >/dev/null
openssl verify -CAfile "$TLS_ROOT" "$TLS_ROOT" >/dev/null
openssl verify -CAfile "$CENTRAL_ROOT" "$ROOT/ca/org1-intermediate/ca-cert.pem" >/dev/null
openssl verify -CAfile "$CENTRAL_ROOT" "$ROOT/ca/org2-intermediate/ca-cert.pem" >/dev/null

a=0; t=0
for org in org1 org2; do
  test "$(grep -Fc "Certificate: intermediatecerts/${org}-ica.pem" "orgs/$org/msp/config.yaml")" -eq 4
  if [[ "$org" == org1 ]]; then port=7056; admin=org1caadmin; else port=7057; admin=org2icaadmin; fi
  verify_enrollment "$org" "${org}admin" "users/$org/${org}admin" admin; ((a+=1))
  verify_enrollment "$org" "${org}client" "users/$org/${org}client" client; ((a+=1))
  for peer in peer0 peer1; do
    id="$peer-$org"; fqdn="$peer.$org.example.com"; out="nodes/$org/peers/$fqdn"
    if [[ "$org" == org1 ]]; then secret_var=ORG1_PEER0_SECRET; [[ "$peer" == peer1 ]] && secret_var=ORG1_PEER1_SECRET
    else secret_var=ORG2_PEER0_SECRET; [[ "$peer" == peer1 ]] && secret_var=ORG2_PEER1_SECRET; fi
    verify_enrollment "$org" "$id" "$out" peer; ((a+=1))
    verify_tls_node "$id" "$fqdn" "$out"; ((t+=1))
  done
  if [[ "$org" == org1 ]]; then id=orderer0-org1; fqdn=orderer0.org1.example.com; out="nodes/org1/orderers/$fqdn"
  else id=orderer1-org2; fqdn=orderer1.org2.example.com; out="nodes/org2/orderers/$fqdn"; fi
  verify_enrollment "$org" "$id" "$out" orderer; ((a+=1))
  verify_tls_node "$id" "$fqdn" "$out"; ((t+=1))
done

test "$(stat -c %a .env)" = 600
for id in central-ca org1-intermediate org2-intermediate; do
  test "$(stat -c %a "ca/$id/fabric-ca-server-config.yaml")" = 600
done
[[ "$a" -eq 10 && "$t" -eq 6 ]]
printf 'PASS all checks: %s enrollment identities; %s node TLS identities; secret/config permissions 0600.\n' "$a" "$t"
