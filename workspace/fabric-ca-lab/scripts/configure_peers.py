#!/usr/bin/env python3
"""Generate four peer-specific core.yaml files from Fabric v3.1.5 sample config."""

from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]
TEMPLATE = ROOT / "templates" / "core.yaml"

PEERS = [
    {
        "id": "peer0.org1.example.com",
        "org": "org1",
        "msp_id": "Org1MSP",
        "host_port": 7051,
        "bootstrap": "peer1.org1.example.com:7051",
    },
    {
        "id": "peer1.org1.example.com",
        "org": "org1",
        "msp_id": "Org1MSP",
        "host_port": 8051,
        "bootstrap": "peer0.org1.example.com:7051",
    },
    {
        "id": "peer0.org2.example.com",
        "org": "org2",
        "msp_id": "Org2MSP",
        "host_port": 9051,
        "bootstrap": "peer1.org2.example.com:7051",
    },
    {
        "id": "peer1.org2.example.com",
        "org": "org2",
        "msp_id": "Org2MSP",
        "host_port": 10051,
        "bootstrap": "peer0.org2.example.com:7051",
    },
]


def find_section(lines, path):
    start, end = 0, len(lines)
    for depth, name in enumerate(path):
        indent = depth * 2
        section_index = None
        for index in range(start, end):
            line = lines[index]
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            line_indent = len(line) - len(line.lstrip(" "))
            if line_indent == indent and stripped == f"{name}:":
                section_index = index
                break
        if section_index is None:
            raise ValueError(f"Missing YAML section: {'.'.join(path[:depth + 1])}")
        section_end = len(lines)
        for index in range(section_index + 1, len(lines)):
            line = lines[index]
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            line_indent = len(line) - len(line.lstrip(" "))
            if line_indent <= indent:
                section_end = index
                break
        start, end = section_index + 1, section_end
    return start, end, len(path) * 2


def set_scalar(lines, parent, key, value):
    start, end, indent = find_section(lines, parent)
    prefix = " " * indent
    active = re.compile(rf"^{re.escape(prefix)}{re.escape(key)}\s*:")
    for index in range(start, end):
        if active.match(lines[index]):
            lines[index] = f"{prefix}{key}: {value}"
            return

    # Several optional settings in the upstream sample are deliberately commented out.
    commented = re.compile(rf"^{re.escape(prefix)}#\s*{re.escape(key)}\s*:")
    for index in range(start, end):
        if commented.match(lines[index]):
            lines[index] = f"{prefix}{key}: {value}"
            return
    raise ValueError(f"Missing YAML key: {'.'.join(parent + (key,))}")


def configure_nodeou_issuer(msp_config, org):
    text = msp_config.read_text(encoding="utf-8")
    old = "Certificate: cacerts/central-ca.pem"
    expected = f"Certificate: intermediatecerts/{org}-ica.pem"
    old_count = text.count(old)
    if old_count not in (0, 4):
        raise SystemExit(f"Unexpected NodeOU config in {msp_config}: found {old_count} root references")
    if old_count:
        text = text.replace(old, expected)
    if text.count(expected) != 4:
        raise SystemExit(f"NodeOU config in {msp_config} must reference {expected} exactly four times")
    msp_config.write_text(text, encoding="utf-8")
    msp_config.chmod(0o644)


def main():
    if not TEMPLATE.is_file():
        raise SystemExit(f"Missing official template: {TEMPLATE}")
    source = TEMPLATE.read_text(encoding="utf-8")
    for spec in PEERS:
        fqdn = spec["id"]
        peer_root = ROOT / "nodes" / spec["org"] / "peers" / fqdn
        for required in (peer_root / "msp" / "config.yaml",
                         peer_root / "msp" / "signcerts" / "cert.pem",
                         peer_root / "tls" / "server.crt",
                         peer_root / "tls" / "server.key",
                         peer_root / "tls" / "ca.crt"):
            if not required.is_file():
                raise SystemExit(f"Required enrollment/TLS file missing: {required}")
        configure_nodeou_issuer(peer_root / "msp" / "config.yaml", spec["org"])

        lines = source.splitlines()
        lines.insert(4, f"# Generated for {fqdn}; edit scripts/configure_peers.py, then regenerate.")
        values = [
            (("peer",), "id", fqdn),
            (("peer",), "networkId", "fabric-ca-lab"),
            (("peer",), "listenAddress", "0.0.0.0:7051"),
            (("peer",), "chaincodeListenAddress", "0.0.0.0:7052"),
            (("peer",), "chaincodeAddress", f"{fqdn}:7052"),
            (("peer",), "address", f"{fqdn}:7051"),
            (("peer",), "mspConfigPath", "/etc/hyperledger/fabric/msp"),
            (("peer",), "localMspId", spec["msp_id"]),
            (("peer",), "fileSystemPath", "/var/hyperledger/production"),
            (("peer", "gossip"), "bootstrap", spec["bootstrap"]),
            (("peer", "gossip"), "endpoint", f"{fqdn}:7051"),
            (("peer", "gossip"), "externalEndpoint", f"{fqdn}:7051"),
            (("peer", "tls"), "enabled", "true"),
            (("vm", "docker", "hostConfig"), "NetworkMode", "fabric-ca-lab"),
        ]
        for parent, key, value in values:
            set_scalar(lines, parent, key, value)

        output = ROOT / "config" / "peers" / fqdn / "core.yaml"
        output.parent.mkdir(parents=True, exist_ok=True)
        output.write_text("\n".join(lines) + "\n", encoding="utf-8")
        output.chmod(0o644)
        print(f"generated {output.relative_to(ROOT)} (MSP={spec['msp_id']}, host-port={spec['host_port']})")


if __name__ == "__main__":
    main()
