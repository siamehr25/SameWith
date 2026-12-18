#!/usr/bin/env python3
"""Generate Fabric private-data collections for the settlement chaincode.

Input JSON is a list such as:
[
  {"bankId": "BankA", "mspId": "BankAMSP"},
  {"bankId": "BankB", "mspId": "BankBMSP"}
]

Each bank receives account, payment and liquidity collections shared only
with the central bank. Private writes require central-bank peer endorsement;
the owning bank can read its own collections but cannot update them alone.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path

IDENTIFIER = re.compile(r"^[A-Za-z0-9_-]{1,64}$")


def build_collections(banks: list[dict[str, str]], central_msp: str) -> list[dict]:
    if not IDENTIFIER.fullmatch(central_msp):
        raise ValueError("central MSP ID contains unsupported characters")

    collections: list[dict] = []
    seen_bank_ids: set[str] = set()
    seen_msp_ids: set[str] = set()

    for bank in banks:
        bank_id = bank.get("bankId", "")
        msp_id = bank.get("mspId", "")
        if not IDENTIFIER.fullmatch(bank_id):
            raise ValueError(f"invalid bankId: {bank_id!r}")
        if not IDENTIFIER.fullmatch(msp_id):
            raise ValueError(f"invalid mspId for {bank_id}: {msp_id!r}")
        if bank_id in seen_bank_ids:
            raise ValueError(f"duplicate bankId: {bank_id}")
        if msp_id in seen_msp_ids or msp_id == central_msp:
            raise ValueError(f"duplicate or central mspId: {msp_id}")
        seen_bank_ids.add(bank_id)
        seen_msp_ids.add(msp_id)

        for prefix in ("account", "payment", "liquidity"):
            collections.append(
                {
                    "name": f"{prefix}Collection{bank_id}",
                    "policy": f"OR('{central_msp}.member', '{msp_id}.member')",
                    "endorsementPolicy": {
                        "signaturePolicy": f"OR('{central_msp}.peer')"
                    },
                    "requiredPeerCount": 1,
                    "maxPeerCount": 2,
                    "blockToLive": 0,
                    "memberOnlyRead": False,
                    "memberOnlyWrite": False,
                }
            )
    return collections


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", help="JSON file containing bankId/mspId objects")
    parser.add_argument(
        "-o", "--output", help="output JSON file; stdout when omitted"
    )
    parser.add_argument(
        "--central-msp", default="CentralBankMSP", help="central bank MSP ID"
    )
    args = parser.parse_args()

    try:
        banks = json.loads(Path(args.input).read_text(encoding="utf-8"))
        if not isinstance(banks, list):
            raise ValueError("input must be a JSON list")
        collections = build_collections(banks, args.central_msp)
    except (OSError, ValueError, json.JSONDecodeError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1

    rendered = json.dumps(collections, indent=2) + "\n"
    if args.output:
        Path(args.output).write_text(rendered, encoding="utf-8")
    else:
        sys.stdout.write(rendered)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
