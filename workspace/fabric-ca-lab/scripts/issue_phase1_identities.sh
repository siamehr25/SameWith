#!/usr/bin/env bash
# Issue organization, user, peer, and orderer identities after all four CAs are up.
# This is a one-shot script: it refuses to repeat registrations/enrollments.
set -euo pipefail
umask 077
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

render_org_nodeou_config() {
  local org="$1" output="$ROOT/orgs/$1/msp/config.yaml"
  sed "s|__ORG_ICA_CERT__|${org}-ica.pem|g" "$ROOT/templates/nodeou-config.yaml" > "$output"
  chmod 644 "$output"
  test "$(grep -Fc "Certificate: intermediatecerts/${org}-ica.pem" "$output")" -eq 4
}

if [[ ! -f .env ]]; then echo 'Missing .env; stop.' >&2; exit 1; fi
if [[ -f users/org1/org1admin/msp/signcerts/cert.pem || -f nodes/org1/peers/peer0.org1.example.com/msp/signcerts/cert.pem ]]; then
  echo 'Phase-1 identities already exist; refusing duplicate registration/enrollment.' >&2
  exit 1
fi
for port in 7054 7055 7056 7057; do
  if ! timeout 2 bash -c "</dev/tcp/127.0.0.1/$port" 2>/dev/null; then
    echo "Required CA listener 127.0.0.1:$port is unavailable." >&2; exit 1
  fi
done
for org in org1 org2; do
  test -s "orgs/$org/msp/cacerts/central-ca.pem"
  test -s "orgs/$org/msp/intermediatecerts/${org}-ica.pem"
  render_org_nodeou_config "$org"
  test -s "orgs/$org/msp/config.yaml"
done

set -a
# shellcheck disable=SC1091
source .env
set +a
export FABRIC_CA_CLIENT_HOME="$ROOT/client"
BIN="$ROOT/bin/fabric-ca-client"
TLS_ROOT="$ROOT/ca/tls-ca/ca-cert.pem"
CENTRAL_ROOT="$ROOT/ca/central-ca/ca-cert.pem"

register_org() {
  local org="$1" id="$2" secret="$3" type="$4" port="$5" admin_msp="$6"
  "$BIN" register --id.name "$id" --id.secret "$secret" --id.type "$type" \
    -u "https://localhost:$port" --tls.certfiles "$TLS_ROOT" --mspdir "$admin_msp" >/dev/null
}
register_tls() {
  local id="$1" secret="$2" type="$3"
  "$BIN" register --id.name "$id" --id.secret "$secret" --id.type "$type" \
    -u https://localhost:7054 --tls.certfiles "$TLS_ROOT" \
    --mspdir "$ROOT/client/tlsadmin/msp" >/dev/null
}
copy_org_trust() {
  local org="$1" msp="$2"
  for d in cacerts intermediatecerts tlscacerts; do
    rm -rf "$msp/$d"
    cp -a "$ROOT/orgs/$org/msp/$d" "$msp/$d"
  done
  install -m 644 "$ROOT/orgs/$org/msp/config.yaml" "$msp/config.yaml"
  chmod 700 "$msp" "$msp/keystore"
  find "$msp/keystore" -maxdepth 1 -type f -exec chmod 600 {} +
}
assert_keypair() {
  local cert="$1" key="$2" a b
  a="$(mktemp)"; b="$(mktemp)"
  openssl x509 -in "$cert" -pubkey -noout | openssl pkey -pubin -outform DER >"$a"
  openssl pkey -in "$key" -pubout -outform DER >"$b"
  cmp -s "$a" "$b"
  rm -f "$a" "$b"
}
enroll_org() {
  local org="$1" id="$2" secret="$3" port="$4" out="$5" role="$6"
  local issuer="$ROOT/ca/$org-intermediate/ca-cert.pem"
  local central="$ROOT/ca/central-ca/ca-cert.pem"
  "$BIN" enroll -u "https://${id}:${secret}@localhost:${port}" \
    --tls.certfiles "$TLS_ROOT" --mspdir "$ROOT/$out/msp" >/dev/null
  copy_org_trust "$org" "$ROOT/$out/msp"
  local cert="$ROOT/$out/msp/signcerts/cert.pem"
  local key
  key="$(find "$ROOT/$out/msp/keystore" -maxdepth 1 -type f -print -quit)"
  test -n "$key"
  openssl verify -CAfile "$central" -untrusted "$issuer" "$cert" >/dev/null
  local subject
  subject="$(openssl x509 -in "$cert" -noout -subject -nameopt RFC2253)"
  [[ "$subject" == *"OU=${role}"* ]] || { echo "Wrong NodeOU for $id" >&2; exit 1; }
  assert_keypair "$cert" "$key"
  chmod 600 "$key"
}
enroll_tls_node() {
  local id="$1" secret="$2" san="$3" fqdn="$4" out="$5"
  local tlsmsp="$ROOT/$out/tls/msp" cert key
  mkdir -p "$ROOT/$out/tls"
  "$BIN" enroll -u "https://${id}:${secret}@localhost:7054" \
    --enrollment.profile tls --csr.hosts "$san" --tls.certfiles "$TLS_ROOT" \
    --mspdir "$tlsmsp" >/dev/null
  cert="$tlsmsp/signcerts/cert.pem"
  key="$(find "$tlsmsp/keystore" -maxdepth 1 -type f -print -quit)"
  test -n "$key"
  install -m 600 "$cert" "$ROOT/$out/tls/server.crt"
  install -m 600 "$key" "$ROOT/$out/tls/server.key"
  install -m 644 "$TLS_ROOT" "$ROOT/$out/tls/ca.crt"
  openssl verify -CAfile "$TLS_ROOT" -verify_hostname "$fqdn" "$ROOT/$out/tls/server.crt" >/dev/null
  assert_keypair "$ROOT/$out/tls/server.crt" "$ROOT/$out/tls/server.key"
}

# Register all enrollment identities with their organization intermediate CA.
register_org org1 org1admin "$ORG1_ADMIN_SECRET" admin 7056 "$ROOT/client/org1caadmin/msp"
register_org org1 org1client "$ORG1_CLIENT_SECRET" client 7056 "$ROOT/client/org1caadmin/msp"
register_org org1 peer0-org1 "$ORG1_PEER0_SECRET" peer 7056 "$ROOT/client/org1caadmin/msp"
register_org org1 peer1-org1 "$ORG1_PEER1_SECRET" peer 7056 "$ROOT/client/org1caadmin/msp"
register_org org1 orderer0-org1 "$ORG1_ORDERER_SECRET" orderer 7056 "$ROOT/client/org1caadmin/msp"
register_org org2 org2admin "$ORG2_ADMIN_SECRET" admin 7057 "$ROOT/client/org2icaadmin/msp"
register_org org2 org2client "$ORG2_CLIENT_SECRET" client 7057 "$ROOT/client/org2icaadmin/msp"
register_org org2 peer0-org2 "$ORG2_PEER0_SECRET" peer 7057 "$ROOT/client/org2icaadmin/msp"
register_org org2 peer1-org2 "$ORG2_PEER1_SECRET" peer 7057 "$ROOT/client/org2icaadmin/msp"
register_org org2 orderer1-org2 "$ORG2_ORDERER_SECRET" orderer 7057 "$ROOT/client/org2icaadmin/msp"

# TLS CA holds independent registrations for node TLS certificates.
register_tls peer0-org1 "$ORG1_PEER0_SECRET" peer
register_tls peer1-org1 "$ORG1_PEER1_SECRET" peer
register_tls orderer0-org1 "$ORG1_ORDERER_SECRET" orderer
register_tls peer0-org2 "$ORG2_PEER0_SECRET" peer
register_tls peer1-org2 "$ORG2_PEER1_SECRET" peer
register_tls orderer1-org2 "$ORG2_ORDERER_SECRET" orderer

# Enrollment MSPs: one organization admin, one app client, two peers, and one orderer per organization.
enroll_org org1 org1admin "$ORG1_ADMIN_SECRET" 7056 users/org1/org1admin admin
enroll_org org1 org1client "$ORG1_CLIENT_SECRET" 7056 users/org1/org1client client
enroll_org org1 peer0-org1 "$ORG1_PEER0_SECRET" 7056 nodes/org1/peers/peer0.org1.example.com peer
enroll_org org1 peer1-org1 "$ORG1_PEER1_SECRET" 7056 nodes/org1/peers/peer1.org1.example.com peer
enroll_org org1 orderer0-org1 "$ORG1_ORDERER_SECRET" 7056 nodes/org1/orderers/orderer0.org1.example.com orderer
enroll_org org2 org2admin "$ORG2_ADMIN_SECRET" 7057 users/org2/org2admin admin
enroll_org org2 org2client "$ORG2_CLIENT_SECRET" 7057 users/org2/org2client client
enroll_org org2 peer0-org2 "$ORG2_PEER0_SECRET" 7057 nodes/org2/peers/peer0.org2.example.com peer
enroll_org org2 peer1-org2 "$ORG2_PEER1_SECRET" 7057 nodes/org2/peers/peer1.org2.example.com peer
enroll_org org2 orderer1-org2 "$ORG2_ORDERER_SECRET" 7057 nodes/org2/orderers/orderer1.org2.example.com orderer

# TLS certificates for each peer/orderer, with SANs matching the planned local DNS names.
enroll_tls_node peer0-org1 "$ORG1_PEER0_SECRET" 'peer0.org1.example.com,localhost,127.0.0.1' peer0.org1.example.com nodes/org1/peers/peer0.org1.example.com
enroll_tls_node peer1-org1 "$ORG1_PEER1_SECRET" 'peer1.org1.example.com,localhost,127.0.0.1' peer1.org1.example.com nodes/org1/peers/peer1.org1.example.com
enroll_tls_node orderer0-org1 "$ORG1_ORDERER_SECRET" 'orderer0.org1.example.com,localhost,127.0.0.1' orderer0.org1.example.com nodes/org1/orderers/orderer0.org1.example.com
enroll_tls_node peer0-org2 "$ORG2_PEER0_SECRET" 'peer0.org2.example.com,localhost,127.0.0.1' peer0.org2.example.com nodes/org2/peers/peer0.org2.example.com
enroll_tls_node peer1-org2 "$ORG2_PEER1_SECRET" 'peer1.org2.example.com,localhost,127.0.0.1' peer1.org2.example.com nodes/org2/peers/peer1.org2.example.com
enroll_tls_node orderer1-org2 "$ORG2_ORDERER_SECRET" 'orderer1.org2.example.com,localhost,127.0.0.1' orderer1.org2.example.com nodes/org2/orderers/orderer1.org2.example.com

printf 'Phase-1 identities issued and verified (10 enrollment identities, 6 node TLS identities).\n'
