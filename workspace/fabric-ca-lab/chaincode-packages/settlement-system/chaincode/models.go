package main

const centralBankMSPID = "CentralBankMSP"

// Deterministic safety caps. They bound chaincode execution and keep int64
// aggregation far from overflow for the snapshot sizes accepted by a cycle.
const (
	maxMonetaryValue      int64 = 1_000_000_000_000_000
	maxSnapshotSize             = 1000
	maxRemovalsCap        int64 = 1000
	maxIterationsCap      int64 = 100
	maxCycleWindowSeconds int64 = 3600
	maxSequence           int64 = 999_999_999_999
	maxTimestamp          int64 = 253_402_300_799 // 9999-12-31T23:59:59Z
)

const (
	eventPaymentQueued           = "PaymentQueued"
	eventPaymentSettled          = "PaymentSettled"
	eventPaymentCancelled        = "PaymentCancelled"
	eventSettlementCycleComplete = "SettlementCycleCompleted"
	eventLiquidityRequested      = "LiquidityRequested"
	eventLiquidityDecided        = "LiquidityDecided"
)

type BankStatus string

const (
	BankStatusActive    BankStatus = "ACTIVE"
	BankStatusSuspended BankStatus = "SUSPENDED"
)

// BankProfile is public metadata. It must not contain balances or limits.
type BankProfile struct {
	BankID        string     `json:"bankId"`
	Name          string     `json:"name"`
	ShebaBankCode string     `json:"shebaBankCode"`
	MSPID         string     `json:"mspId"`
	Status        BankStatus `json:"status"`
}

// BankSettlementAccount is private data shared only by the central bank and
// the owning bank. Amounts are integer minor units; floating point is not used.
type BankSettlementAccount struct {
	BankID                string `json:"bankId"`
	AvailableBalance      int64  `json:"availableBalance"`
	ReservedBalance       int64  `json:"reservedBalance"`
	ReserveAccountBalance int64  `json:"reserveAccountBalance"`
	IntradayCreditLimit   int64  `json:"intradayCreditLimit"`
	IntradayCreditUsed    int64  `json:"intradayCreditUsed"`
	NetDebitCap           int64  `json:"netDebitCap"`
	CollateralValue       int64  `json:"collateralValue"`
}

type AccountLimits struct {
	IntradayCreditLimit int64 `json:"intradayCreditLimit"`
	NetDebitCap         int64 `json:"netDebitCap"`
	CollateralValue     int64 `json:"collateralValue"`
}

type PaymentTier string

const (
	PaymentTierUrgent      PaymentTier = "URGENT"
	PaymentTierNearInstant PaymentTier = "NEAR_INSTANT"
	PaymentTierBatch       PaymentTier = "BATCH"
)

type PaymentStatus string

const (
	PaymentStatusQueued    PaymentStatus = "QUEUED"
	PaymentStatusSettled   PaymentStatus = "SETTLED"
	PaymentStatusRejected  PaymentStatus = "REJECTED"
	PaymentStatusCancelled PaymentStatus = "CANCELLED"
	PaymentStatusExpired   PaymentStatus = "EXPIRED"
)

// Payment is the public part of an instruction. Amount and IBANs are private.
type Payment struct {
	PaymentID              string        `json:"paymentId"`
	PayerBankID            string        `json:"payerBankId"`
	PayeeBankID            string        `json:"payeeBankId"`
	Tier                   PaymentTier   `json:"tier"`
	Status                 PaymentStatus `json:"status"`
	RegisteredAt           int64         `json:"registeredAt"`
	Deadline               int64         `json:"deadline"`
	Sequence               int64         `json:"sequence"`
	EarlySettlementAllowed bool          `json:"earlySettlementAllowed"`
	SettlementCycleID      string        `json:"settlementCycleId"`
	SettledAt              int64         `json:"settledAt"`
	DeadlineBreached       bool          `json:"deadlineBreached"`
	DeadlineBreachedAt     int64         `json:"deadlineBreachedAt"`
	RejectionReason        string        `json:"rejectionReason"`
}

// PaymentPrivateDetails is stored in the payer bank's payment collection.
type PaymentPrivateDetails struct {
	PaymentID      string `json:"paymentId"`
	Amount         int64  `json:"amount"`
	DebtorIBAN     string `json:"debtorIban"`
	CreditorIBAN   string `json:"creditorIban"`
	Description    string `json:"description"`
	ReservedAmount int64  `json:"reservedAmount"`
}

// PaymentReceipt is written to the payee bank's payment collection when an
// instruction becomes final. It gives the payee the amount and creditor IBAN
// needed to credit its customer without exposing the payer's private details.
type PaymentReceipt struct {
	PaymentID         string `json:"paymentId"`
	PayerBankID       string `json:"payerBankId"`
	PayeeBankID       string `json:"payeeBankId"`
	Amount            int64  `json:"amount"`
	CreditorIBAN      string `json:"creditorIban"`
	SettlementCycleID string `json:"settlementCycleId"`
	SettledAt         int64  `json:"settledAt"`
}

type LiquidityRequestType string

const (
	LiquidityTransferFromReserve LiquidityRequestType = "TRANSFER_FROM_RESERVE"
	LiquidityIntradayCredit      LiquidityRequestType = "INTRADAY_CREDIT"
)

type LiquidityRequestStatus string

const (
	LiquidityRequestPending  LiquidityRequestStatus = "PENDING_APPROVAL"
	LiquidityRequestApproved LiquidityRequestStatus = "APPROVED"
	LiquidityRequestRejected LiquidityRequestStatus = "REJECTED"
)

// LiquidityRequest is private to the requesting bank and the central bank.
type LiquidityRequest struct {
	RequestID string                 `json:"requestId"`
	BankID    string                 `json:"bankId"`
	Type      LiquidityRequestType   `json:"type"`
	Amount    int64                  `json:"amount"`
	Status    LiquidityRequestStatus `json:"status"`
	CreatedAt int64                  `json:"createdAt"`
	DecidedAt int64                  `json:"decidedAt"`
}

type SettlementCycleResult struct {
	CycleID                    string                `json:"cycleId"`
	CycleTime                  int64                 `json:"cycleTime"`
	SettledPaymentIDs          []string              `json:"settledPaymentIds"`
	RemainingPaymentIDs        []string              `json:"remainingPaymentIds"`
	SkippedPaymentIDs          []string              `json:"skippedPaymentIds"`
	DeadlineFallbackPaymentIDs []string              `json:"deadlineFallbackPaymentIds"`
	DeadlineBreachedPaymentIDs []string              `json:"deadlineBreachedPaymentIds"`
	DeadlineAtRiskPaymentIDs   []string              `json:"deadlineAtRiskPaymentIds"`
	Iterations                 int64                 `json:"iterations"`
	Trace                      *SettlementCycleTrace `json:"trace,omitempty"`
}

// SettlementCycleRecord makes a cycle ID idempotent. Repeating the exact same
// request returns the stored result instead of applying balances again.
type SettlementCycleRecord struct {
	CycleID              string                `json:"cycleId"`
	CycleTime            int64                 `json:"cycleTime"`
	MaxRemovals          int64                 `json:"maxRemovals"`
	MaxIterations        int64                 `json:"maxIterations"`
	NearDeadlineWindow   int64                 `json:"nearDeadlineWindow"`
	DeadlineSafetyMargin int64                 `json:"deadlineSafetyMargin"`
	SnapshotIDs          []string              `json:"snapshotIds"`
	Result               SettlementCycleResult `json:"result"`
}
