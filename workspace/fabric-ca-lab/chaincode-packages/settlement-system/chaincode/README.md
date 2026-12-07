# Settlement Chaincode

Balance-based Hyperledger Fabric chaincode draft for the thesis interbank
settlement model. One chaincode contains five named contracts so public
payment status and private account balances can change in one transaction.

This is executable thesis code, not a production banking system. It has not
yet been deployed to a live Fabric network in this workspace.

## Implemented algorithm stages

| Stage | Implementation |
|---|---|
| 1. Admission/classification | `PaymentContract.SubmitPayment` checks payer identity, active banks/accounts, duplicate ID, tier, times, amount, reserve and Iranian IBAN format/check digits/bank codes. Amount and IBANs arrive in transient data. |
| 2. Liquidity feasibility | `calculatePositions`, `isFeasible`, `bankDeficit` and `liquidityCapacity` in `algorithm.go`. Only reserves attached to orders inside the candidate count. Net debit cap is a separate constraint. |
| 3. Immediate gross settlement | A feasible `URGENT` payment settles gross inside `SubmitPayment`; an infeasible urgent payment is queued. |
| 4. Priority queue | Durable queue index ordered by tier rank, deadline, sequence and payment ID. Feasible later orders can bypass blocked orders during cycle selection. |
| 5. Cycle snapshot | External scheduler queries `GetQueuedPaymentIDs`, then supplies IDs to `RunSettlementCycle`. Chaincode deduplicates and revalidates status, registration time, tier eligibility and active banks. Unknown/ineligible IDs are reported as skipped. |
| 6. Multilateral offsetting | The whole eligible snapshot is first tested all-or-nothing through net positions. |
| 7. Partial removal | Lowest-priority removable outgoing order of the bank with largest deficit is removed from the candidate only. Urgent and near-deadline orders are protected. The order remains `QUEUED`. |
| 8. Multiple-bilateral offsetting | Reciprocal bank pairs are grouped through an in-memory directed payment graph and tried in priority order. |
| 9. Repetition/gridlock handling | The cascade repeats on the remainder while progress is made, bounded by `maxIterations`. |
| 10. Deadline fallback | At `deadline - deadlineSafetyMargin`, remaining orders are tried gross one by one. If liquidity or net debit cap still blocks settlement, the order stays queued; passed deadlines are recorded as breached and pre-deadline failures as at risk. |
| 11. Atomic finalisation | Account balances, reserve consumption/release, intraday-credit use/repayment, payment status, queue deletion and payee receipt are written in the same Fabric transaction. |
| 12. Privacy/access control | Per-bank private collections, transient sensitive inputs, MSP checks in chaincode and central-bank-only private-write endorsement. |

Stage 13 evaluation baselines are implemented separately in `../settlement_evaluation.py`; they are not part of this chaincode package.

## Contracts

| Contract | Main functions | Purpose |
|---|---|---|
| `BankRegistryContract` | `RegisterBank`, `UpdateBankStatus`, `GetBank` | Public bank metadata only: ID, name, Sheba bank code, MSP ID, status. |
| `AccountContract` | `CreateSettlementAccount`, `GetSettlementAccount`, `UpdateLimits` | Private settlement account shared by central bank and owning bank. |
| `PaymentContract` | `SubmitPayment`, `GetPayment`, `GetPaymentDetails`, `GetPaymentReceipt`, `CancelPayment` | Admission, immediate urgent settlement, queueing, private details/receipt and payer-only cancellation. |
| `LiquidityContract` | `RequestLiquidity`, `GetLiquidityRequest`, `ApproveLiquidityRequest`, `RejectLiquidityRequest` | Reserve transfer or collateral-backed intraday-credit limit increase after central-bank approval. No arbitrary balance creation. |
| `SettlementContract` | `GetQueuedPaymentIDs`, `RunSettlementCycle` | Priority snapshot query and the settlement cascade. |

## Data structures used inside a cycle

- Slice: snapshot, candidate, remaining and settled ID lists.
- Hash map: accounts by bank, net outflow/reserve/capacity/deficit by bank,
  graph adjacency and bank-pair index, duplicate/removed ID sets.
- Directed graph: banks are nodes and payment instructions are weighted
  edges; used explicitly for reciprocal pair grouping.
- Binary heap: temporary priority queue that produces the deterministic
  order tier → deadline → sequence → payment ID.
- Ledger key-value state: durable banks, payments, queue index and cycle
  records; private collections hold accounts, payment details/receipts and
  liquidity requests.

The graph and heap are rebuilt in memory for each execution. They are not
stored on the ledger.

## State keys and collections

```text
BANK~BankA
PAYMENT~P1001
QUEUE~QUEUED~1~000000001600~000000000001~P1001
CYCLE~cycle-20261207-001
SYSTEM~LAST_CYCLE_TIME

accountCollectionBankA:
  ACCOUNT~BankA
paymentCollectionBankA:
  PAYMENT_DETAILS~P1001       when BankA is payer
  PAYMENT_RECEIPT~P1000       when BankA is payee
liquidityCollectionBankA:
  LIQUIDITY_REQUEST~L1001
```

Each bank has `accountCollection<BankID>`, `paymentCollection<BankID>` and
`liquidityCollection<BankID>`, shared only by the central bank and that bank.
Generate a collections file with:

```bash
python3 tools/generate_collections_config.py tools/banks.example.json \
  -o collections_config.json
```

Adding a bank requires adding its three collections and updating the
chaincode definition.

## Endorsement and caller identity

The model explicitly assumes a trusted central-bank settlement operator.

- Private-data writes require `CentralBankMSP.peer` endorsement.
- The chaincode definition should likewise use a central-bank endorsement
  policy for public-state writes in this design.
- Caller identity is still checked in chaincode: a bank can submit/cancel
  only its own payments and request liquidity only for itself; only the
  central bank can register banks, create accounts, update limits, approve
  liquidity and run settlement cycles.
- The owning bank can read its private account/details/receipts/requests,
  but cannot validly write them alone.
- There is deliberately no `SetBalance` function.

This central endorsement is necessary in the current private-data layout
because immediate urgent settlement and multilateral cycles update several
banks' private accounts, which only the central-bank peer can read.

## Transient fields

Sensitive values must not be public transaction arguments:

- `CreateSettlementAccount`: transient `account`
- `UpdateLimits`: transient `limits`
- `SubmitPayment`: transient `paymentDetails`
- `RequestLiquidity`: transient `liquidityRequest`

## Events

Event payloads contain only an ID, never amount or IBAN:

- `PaymentQueued` — payment ID
- `PaymentSettled` — payment ID, for immediate urgent settlement
- `PaymentCancelled` — payment ID
- `SettlementCycleCompleted` — cycle ID
- `LiquidityRequested` — request ID
- `LiquidityDecided` — request ID

The external scheduler listens for `PaymentQueued`, debounces nearby events,
queries the queue and submits a cycle. A periodic ticker is still required
for deadlines and recovery after missed events.

## Cycle call

```text
SettlementContract:RunSettlementCycle(
  cycleId,
  cycleTime,
  maxRemovals,
  maxIterations,
  nearDeadlineWindow,
  deadlineSafetyMargin,
  snapshotIdsJSON
)
```

Safety caps in chaincode: at most 1000 snapshot IDs, 1000 removals, 100
iterations and 3600 seconds for each cycle window. `cycleTime` cannot move
backwards. A `cycleId` is idempotent: repeating the exact request returns the
stored result without changing balances again; reusing it for a different
request is rejected.

Batch orders enter a cycle at their deadline unless
`earlySettlementAllowed=true`. Urgent and near-instant orders may offset
before their deadlines.

## Tests

```bash
go test ./...
go vet ./...
go build -o /tmp/settlement-chaincode .
```

Tests use an in-memory mock ledger; they do not prove Fabric deployment,
endorsement, private-data dissemination, MVCC behaviour or network
throughput. Those require a Fabric test network.

## Open decisions

- Token-based versus balance-based remains formally undecided; this code is
  balance-based.
- Exact production values for priority aging, cycle caps, near-deadline
  window and deadline safety margin still need thesis parameter choices.
- Complete liquidity shortage at deadline currently leaves the payment queued
  and records the breach; expiry/rejection would be a separate policy.
- Scheduler high availability, leader election and monitoring are deployment
  concerns outside the chaincode.
