#!/usr/bin/env python3
"""Configure four local Fabric CA servers for a development network.

Run only before the CA processes have been started. Secrets are read from the
0600 .env file and are never printed. The CA configs contain bootstrap and
parent-CA credentials, so they are also written with mode 0600.
"""
from pathlib import Path
import os
import yaml

ROOT = Path(__file__).resolve().parents[1]
ENV_FILE = ROOT / ".env"

def read_env():
    values = {}
    for line in ENV_FILE.read_text(encoding="utf-8").splitlines():
        if not line or line.lstrip().startswith("#"):
            continue
        key, value = line.split("=", 1)
        values[key] = value
    return values

def load(path):
    return yaml.safe_load(path.read_text(encoding="utf-8"))

def save(path, data):
    path.write_text(yaml.safe_dump(data, sort_keys=False), encoding="utf-8")
    path.chmod(0o600)

def configure(folder, port, operations_port, caname, bootstrap_id, secret_key,
              csr_cn, hosts, tls_mode, env, parent=False):
    path = ROOT / "ca" / folder / "fabric-ca-server-config.yaml"
    config = load(path)
    config["port"] = port
    config["tls"]["enabled"] = True
    config["operations"]["listenAddress"] = f"127.0.0.1:{operations_port}"
    config["ca"]["name"] = caname
    config["csr"]["cn"] = csr_cn
    config["csr"]["hosts"] = hosts
    config["registry"]["identities"][0]["name"] = bootstrap_id
    config["registry"]["identities"][0]["pass"] = env[secret_key]
    if tls_mode == "self-signed-root":
        # TLS root serves only TLS certificates; do not allow it to issue CA certs.
        config["signing"]["profiles"].pop("ca", None)
    elif tls_mode == "tls-issued":
        config["tls"]["certfile"] = "tls/server.crt"
        config["tls"]["keyfile"] = "tls/server.key"
    if parent:
        config["csr"]["ca"]["pathlength"] = 1
        config["signing"]["profiles"]["ca"]["caconstraint"]["maxpathlen"] = 1
    if folder.startswith("org") and folder.endswith("-intermediate"):
        org = "org1" if folder.startswith("org1") else "org2"
        config["csr"]["ca"]["pathlength"] = 0
        config["signing"]["profiles"]["ca"]["caconstraint"]["maxpathlen"] = 0
        config["tls"]["certfile"] = "tls/server.crt"
        config["tls"]["keyfile"] = "tls/server.key"
        config["intermediate"]["parentserver"]["url"] = (
            "https://centraladmin:" + env["CENTRAL_BOOTSTRAP_SECRET"] + "@localhost:7055"
        )
        config["intermediate"]["parentserver"]["caname"] = "central-ca"
        config["intermediate"]["enrollment"]["hosts"] = hosts
        config["intermediate"]["enrollment"]["profile"] = "ca"
        config["intermediate"]["tls"]["certfiles"] = ["../tls-ca/ca-cert.pem"]
        config["csr"]["cn"] = ""
    save(path, config)


def main():
    if not ENV_FILE.exists():
        raise SystemExit("Missing .env. Run the initial bootstrap step first.")
    env = read_env()
    configure("tls-ca", 7054, 9443, "tls-ca", "tlsadmin",
              "TLS_BOOTSTRAP_SECRET", "tls-ca",
              ["localhost", "127.0.0.1", "tls-ca"],
              "self-signed-root", env)
    configure("central-ca", 7055, 9444, "central-ca", "centraladmin",
              "CENTRAL_BOOTSTRAP_SECRET", "central-ca",
              ["localhost", "127.0.0.1", "central-ca"],
              "tls-issued", env, parent=True)
    configure("org1-intermediate", 7056, 9445, "org1-ica", "org1icaadmin",
              "ORG1_ICA_BOOTSTRAP_SECRET", "",
              ["localhost", "127.0.0.1", "org1-ica"],
              "tls-issued", env)
    configure("org2-intermediate", 7057, 9446, "org2-ica", "org2icaadmin",
              "ORG2_ICA_BOOTSTRAP_SECRET", "",
              ["localhost", "127.0.0.1", "org2-ica"],
              "tls-issued", env)
    # Make the intermediate path length explicit after configuring both.
    for folder in ("org1-intermediate", "org2-intermediate"):
        path = ROOT / "ca" / folder / "fabric-ca-server-config.yaml"
        cfg = load(path)
        cfg["intermediate"]["enrollment"]["profile"] = "ca"
        save(path, cfg)
    print("CA configuration written with restricted file permissions.")

if __name__ == "__main__":
    main()
