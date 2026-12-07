# Settlement Scheduler / زمان‌بند تسویه

External Fabric Gateway client for the thesis settlement chaincode. It listens
for `PaymentQueued` events, debounces bursts, periodically checks the queue,
queries a snapshot of queued payment IDs, and submits one settlement cycle at
a time through the central bank peer.

کلاینت بیرونی Fabric Gateway برای چین‌کد تسویه پایان‌نامه است. رویدادهای
`PaymentQueued` را گوش می‌دهد، رویدادهای نزدیک را debounce می‌کند، صف را
به‌صورت دوره‌ای بررسی می‌کند، Snapshot شناسه‌های در صف را می‌گیرد و هر بار
یک چرخه تسویه را از طریق Peer بانک مرکزی ارسال می‌کند.

## Chaincode API contract / قرارداد API چین‌کد

Defaults / مقادیر پیش‌فرض:

- Chaincode: `settlement-cc`
- Named contract: `SettlementContract`
- Event: `PaymentQueued`, payload is only `paymentID`
- Query:

```go
GetQueuedPaymentIDs(limit int64) ([]string, error)
```

- Submit:

```go
RunSettlementCycle(
    cycleID string,
    cycleTime int64,
    maxRemovals int64,
    maxIterations int64,
    nearDeadlineWindow int64,
    deadlineSafetyMargin int64,
    snapshotIDsJSON string,
)
```

The scheduler sends all Gateway arguments as strings, in exactly the order
above. `cycleTime` is Unix time in seconds. `nearDeadlineWindow` and
`deadlineSafetyMargin` are also treated as seconds.

زمان‌بند همه آرگومان‌های Gateway را به‌صورت رشته و دقیقاً با ترتیب بالا
می‌فرستد. `cycleTime` زمان Unix برحسب ثانیه است و
`nearDeadlineWindow` و `deadlineSafetyMargin` نیز ثانیه در نظر گرفته می‌شوند.

## Behaviour / رفتار

1. On startup, optionally check the queue immediately.
2. Subscribe to chaincode events on the configured channel/chaincode.
3. Ignore events other than `PaymentQueued`. The payload is only a wake-up
   hint; it is not trusted as the snapshot.
4. Debounce event bursts using a quiet period plus a maximum-wait cap, so a
   continuous event stream cannot postpone cycles indefinitely.
5. Also run a periodic ticker. This catches payments queued before startup,
   events missed while disconnected, and liquidity/deadline changes that do
   not produce `PaymentQueued`.
6. For each trigger, call `GetQueuedPaymentIDs(queueLimit)`, remove empty or
   duplicate IDs while preserving order, and skip submission if empty.
7. Generate a unique `cycleID`, build one immutable cycle request, and submit
   `RunSettlementCycle`.
8. Only one cycle runs at a time in this process. Extra triggers coalesce
   into at most one pending re-check.

رفتار فارسی: در شروع، در صورت فعال‌بودن گزینه مربوط، صف فوراً بررسی
می‌شود. سپس زمان‌بند رویدادها را با quiet period و سقف max-wait debounce
می‌کند و هم‌زمان ticker دوره‌ای دارد. Payload رویداد فقط برای بیدارکردن
زمان‌بند است؛ Snapshot معتبر همیشه از `GetQueuedPaymentIDs` گرفته می‌شود.
در هر فرایند فقط یک چرخه هم‌زمان اجرا می‌شود و triggerهای اضافی ادغام
می‌شوند.

## Retry and idempotency / تلاش مجدد و یکتایی

Retryable failures are retried a bounded number of times with exponential
backoff:

- commit validation code `MVCC_READ_CONFLICT`;
- commit validation code `PHANTOM_READ_CONFLICT`;
- submit or commit-status failures where the outcome may be unknown;
- selected transient gRPC failures such as `Unavailable` and
  `DeadlineExceeded`.

Every retry sends **exactly the same business request**: same `cycleID`, same
`cycleTime`, same parameters, and same snapshot JSON. The Gateway SDK creates
a fresh Fabric proposal/transaction for each attempt.

This is safe for unknown outcomes only if chaincode treats a repeated
`cycleID` idempotently: if the first attempt actually committed, a second
attempt with the same `cycleID` must not settle the same cycle again.
Deterministic endorsement failures are not retried.

در خطاهای MVCC/phantom و خطاهایی که نتیجه نهایی آن‌ها نامعلوم است، همان
درخواست کسب‌وکاری بدون تغییر و با همان `cycleID` به‌صورت محدود retry
می‌شود. برای امن‌بودن حالت نامعلوم، چین‌کد باید `cycleID` تکراری را
idempotent مدیریت کند تا چرخه‌ای که قبلاً Commit شده دوباره اعمال نشود.

## Configuration / پیکربندی

Configuration is read from `SETTLEMENT_*` environment variables first; flags
override environment values.

پیکربندی ابتدا از متغیرهای محیطی `SETTLEMENT_*` خوانده می‌شود و flagها بر
آن‌ها اولویت دارند.

| Flag | Environment | Default | Meaning |
|---|---|---:|---|
| `--peer-endpoint` | `SETTLEMENT_PEER_ENDPOINT` | required | Central peer Gateway endpoint `host:port` |
| `--tls-ca-cert` | `SETTLEMENT_TLS_CA_CERT` | required unless insecure | Peer TLS CA PEM file |
| `--tls-server-name` | `SETTLEMENT_TLS_SERVER_NAME` | empty | TLS server-name override |
| `--tls-client-cert` | `SETTLEMENT_TLS_CLIENT_CERT` | empty | Optional mTLS client certificate |
| `--tls-client-key` | `SETTLEMENT_TLS_CLIENT_KEY` | empty | Optional mTLS client key |
| `--insecure` | `SETTLEMENT_INSECURE` | `false` | Disable TLS, development only |
| `--identity-cert` | `SETTLEMENT_IDENTITY_CERT` | required | Central-bank identity certificate PEM |
| `--identity-key` | `SETTLEMENT_IDENTITY_KEY` | required | Central-bank identity private-key PEM |
| `--msp-id` | `SETTLEMENT_MSP_ID` | required | Central-bank MSP ID |
| `--channel` | `SETTLEMENT_CHANNEL` | `settlement-channel` | Fabric channel |
| `--chaincode` | `SETTLEMENT_CHAINCODE` | `settlement-cc` | Chaincode name |
| `--contract` | `SETTLEMENT_CONTRACT` | `SettlementContract` | Named contract |
| `--queue-limit` | `SETTLEMENT_QUEUE_LIMIT` | `500` | Maximum IDs in one snapshot |
| `--max-removals` | `SETTLEMENT_MAX_REMOVALS` | `500` | Chaincode `maxRemovals` |
| `--max-iterations` | `SETTLEMENT_MAX_ITERATIONS` | `10` | Chaincode `maxIterations` |
| `--near-deadline-window` | `SETTLEMENT_NEAR_DEADLINE_WINDOW` | `60` | Chaincode `nearDeadlineWindow`, seconds |
| `--deadline-safety-margin` | `SETTLEMENT_DEADLINE_SAFETY_MARGIN` | `5` | Chaincode `deadlineSafetyMargin`, seconds |
| `--ticker-interval` | `SETTLEMENT_TICKER_INTERVAL` | `5s` | Periodic queue check |
| `--debounce-quiet` | `SETTLEMENT_DEBOUNCE_QUIET` | `500ms` | Event quiet period |
| `--debounce-max-wait` | `SETTLEMENT_DEBOUNCE_MAX_WAIT` | `2s` | Maximum event debounce delay |
| `--request-timeout` | `SETTLEMENT_REQUEST_TIMEOUT` | `30s` | Evaluate/endorse/submit timeout |
| `--commit-timeout` | `SETTLEMENT_COMMIT_TIMEOUT` | `60s` | Commit-status timeout |
| `--event-reconnect-delay` | `SETTLEMENT_EVENT_RECONNECT_DELAY` | `2s` | Event stream reconnect delay |
| `--retry-attempts` | `SETTLEMENT_RETRY_ATTEMPTS` | `4` | Total attempts, including first |
| `--retry-backoff` | `SETTLEMENT_RETRY_BACKOFF` | `250ms` | Initial retry backoff |
| `--retry-max-backoff` | `SETTLEMENT_RETRY_MAX_BACKOFF` | `5s` | Maximum retry backoff |
| `--run-on-startup` | `SETTLEMENT_RUN_ON_STARTUP` | `true` | Check queue at startup |
| `--cycle-id-prefix` | `SETTLEMENT_CYCLE_ID_PREFIX` | `cycle` | Generated cycle ID prefix |

## Run / اجرا

Example with flags / مثال با flag:

```bash
cd ~/workspace/goals/blockchain-banking-thesis/files/settlement-scheduler

~/workspace/tools/go/bin/go run . \
  --peer-endpoint=peer0.centralbank.example.org:7051 \
  --tls-ca-cert=/path/to/peer-tls-ca.pem \
  --tls-server-name=peer0.centralbank.example.org \
  --identity-cert=/path/to/central-bank-user-cert.pem \
  --identity-key=/path/to/central-bank-user-key.pem \
  --msp-id=CentralBankMSP \
  --channel=settlement-channel \
  --chaincode=settlement-cc \
  --contract=SettlementContract \
  --queue-limit=500 \
  --max-removals=500 \
  --max-iterations=10 \
  --near-deadline-window=60 \
  --deadline-safety-margin=5
```

Example with environment variables / مثال با متغیر محیطی:

```bash
export SETTLEMENT_PEER_ENDPOINT=peer0.centralbank.example.org:7051
export SETTLEMENT_TLS_CA_CERT=/path/to/peer-tls-ca.pem
export SETTLEMENT_TLS_SERVER_NAME=peer0.centralbank.example.org
export SETTLEMENT_IDENTITY_CERT=/path/to/central-bank-user-cert.pem
export SETTLEMENT_IDENTITY_KEY=/path/to/central-bank-user-key.pem
export SETTLEMENT_MSP_ID=CentralBankMSP
export SETTLEMENT_CHANNEL=settlement-channel
export SETTLEMENT_NEAR_DEADLINE_WINDOW=60

~/workspace/tools/go/bin/go run .
```

For mutual TLS, also set `--tls-client-cert` and `--tls-client-key`. The
scheduler computes the SHA-256 hash of the TLS client certificate and passes
it to the Gateway SDK, as required for mTLS Gateway connections.

برای mTLS، گزینه‌های `--tls-client-cert` و `--tls-client-key` را هم تنظیم
کنید. زمان‌بند هش SHA-256 گواهی کلاینت TLS را محاسبه و به Gateway SDK
می‌دهد.

## Build and test / ساخت و تست

```bash
cd ~/workspace/goals/blockchain-banking-thesis/files/settlement-scheduler
~/workspace/tools/go/bin/go test ./...
~/workspace/tools/go/bin/go vet ./...
~/workspace/tools/go/bin/go build -o settlement-scheduler .
```

Unit tests cover configuration parsing/validation, cycle argument order,
debounce quiet/max-wait behaviour, snapshot normalization, empty-queue
behaviour, retry classification/limits, and identical-request retry after an
MVCC conflict. They do not require a real Fabric network.

تست‌های واحد، پیکربندی، ترتیب آرگومان‌ها، debounce، Snapshot، صف خالی،
دسته‌بندی و سقف retry و یکسان‌ماندن درخواست پس از MVCC را بدون شبکه واقعی
Fabric بررسی می‌کنند.

## Assumptions and limitations / فرض‌ها و محدودیت‌ها

- The identity supplied to the scheduler is the central-bank identity and is
  authorized by chaincode/endorsement policy to query the queue and run
  settlement cycles.
- Chaincode must revalidate snapshot IDs and account state; the scheduler is
  only a trigger/snapshot proposer, not the source of truth.
- Chaincode must make repeated `cycleID` values idempotent for unknown-outcome
  retries.
- Event subscription starts from the next committed block; no persistent
  checkpoint is stored. Startup check plus periodic ticker recover missed
  work by re-querying the queue.
- Run one active scheduler instance unless chaincode/operations provide leader
  election. Multiple instances may submit competing cycles; MVCC and cycle
  idempotency reduce damage but do not provide scheduling fairness.
- The Fabric Gateway Go SDK is pinned to `v1.5.0` because the available Go
  toolchain is `1.22.2`; newer SDK releases may require a newer Go version.
- No real peer/network integration test is included in this directory.

فرض‌ها: هویت زمان‌بند، هویت بانک مرکزی و مجاز به اجرای چرخه است؛ چین‌کد
باید Snapshot و وضعیت حساب‌ها را دوباره اعتبارسنجی کند و `cycleID` تکراری
را idempotent مدیریت کند. Checkpoint رویداد ذخیره نمی‌شود و بررسی شروع و
ticker دوره‌ای کارهای جاافتاده را با Query دوباره صف جبران می‌کنند. بدون
leader election فقط یک نمونه فعال اجرا شود.
