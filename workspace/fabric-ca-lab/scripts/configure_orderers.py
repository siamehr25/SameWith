#!/usr/bin/env python3
"""Generate per-orderer Fabric v3.1.5 configs from templates/orderer.yaml."""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TEMPLATE = ROOT / "templates" / "orderer.yaml"
ORDERERS = [
    {"fqdn": "orderer0.org1.example.com", "org": "org1", "msp_id": "Org1MSP"},
    {"fqdn": "orderer1.org2.example.com", "org": "org2", "msp_id": "Org2MSP"},
]


def main() -> None:
    if not TEMPLATE.is_file():
        raise SystemExit(f"Missing orderer template: {TEMPLATE}")
    template = TEMPLATE.read_text(encoding="utf-8")

    for spec in ORDERERS:
        fqdn = spec["fqdn"]
        node = ROOT / "nodes" / spec["org"] / "orderers" / fqdn
        required = (
            node / "msp" / "config.yaml",
            node / "msp" / "signcerts" / "cert.pem",
            node / "tls" / "server.crt",
            node / "tls" / "server.key",
            node / "tls" / "ca.crt",
        )
        missing = [path.relative_to(ROOT) for path in required if not path.is_file()]
        if missing:
            raise SystemExit(f"Required artifact(s) missing for {fqdn}: {', '.join(map(str, missing))}")

        msp_config = (node / "msp" / "config.yaml").read_text(encoding="utf-8")
        if "Enable: true" not in msp_config or "OrdererOUIdentifier:" not in msp_config:
            raise SystemExit(f"NodeOU orderer role is not enabled in {node / 'msp' / 'config.yaml'}")

        config = template.replace("{{MSP_ID}}", spec["msp_id"])
        config = config.replace(
            "# Generated per-node configuration lives under config/orderers/<orderer-FQDN>/.\n",
            f"# Generated for {fqdn}; edit scripts/configure_orderers.py, then regenerate.\n",
        )
        if "{{" in config or "}}" in config:
            raise SystemExit(f"Unresolved template placeholder while generating {fqdn}")

        output = ROOT / "config" / "orderers" / fqdn / "orderer.yaml"
        output.parent.mkdir(parents=True, exist_ok=True)
        output.write_text(config, encoding="utf-8")
        output.chmod(0o644)
        print(f"generated {output.relative_to(ROOT)} (MSP={spec['msp_id']})")


if __name__ == "__main__":
    main()
