package main

import "sort"

// SettlementCycleTrace is deterministic diagnostic data returned only to the
// central bank as part of SettlementCycleResult. It deliberately excludes
// IBANs and payment descriptions. Amounts are integer minor units.
type SettlementCycleTrace struct {
	Version             int64                 `json:"version"`
	Source              string                `json:"source"`
	SnapshotPaymentIDs  []string              `json:"snapshotPaymentIds"`
	EligiblePaymentIDs  []string              `json:"eligiblePaymentIds"`
	Skipped             []TraceSkippedPayment `json:"skipped"`
	PriorityOrder       []TraceOrder          `json:"priorityOrder"`
	Iterations          []TraceIteration      `json:"iterations"`
	Deadline            TraceDeadline         `json:"deadline"`
	SettledPaymentIDs   []string              `json:"settledPaymentIds"`
	RemainingPaymentIDs []string              `json:"remainingPaymentIds"`
	Accounts            []TraceAccount        `json:"accounts"`
	Liquidity           TraceLiquidity        `json:"liquidity"`
}

type TraceSkippedPayment struct {
	PaymentID string `json:"paymentId"`
	Reason    string `json:"reason"`
}

type TraceOrder struct {
	PaymentID      string      `json:"paymentId"`
	PayerBankID    string      `json:"payerBankId"`
	PayeeBankID    string      `json:"payeeBankId"`
	Tier           PaymentTier `json:"tier"`
	Deadline       int64       `json:"deadline"`
	Sequence       int64       `json:"sequence"`
	Amount         int64       `json:"amount"`
	ReservedAmount int64       `json:"reservedAmount"`
}

type TracePosition struct {
	BankID        string `json:"bankId"`
	NetOutflow    int64  `json:"netOutflow"`
	ReservedInSet int64  `json:"reservedInSet"`
	Capacity      int64  `json:"capacity"`
	Deficit       int64  `json:"deficit"`
}

type TraceRemoval struct {
	PaymentID     string `json:"paymentId"`
	DeficitBankID string `json:"deficitBankId"`
	DeficitBefore int64  `json:"deficitBefore"`
	DeficitAfter  int64  `json:"deficitAfter"`
	Reason        string `json:"reason"`
}

type TraceCandidate struct {
	CandidatePaymentIDs []string        `json:"candidatePaymentIds"`
	Feasible            bool            `json:"feasible"`
	InitialPositions    []TracePosition `json:"initialPositions"`
	CandidatePositions  []TracePosition `json:"candidatePositions"`
	Removals            []TraceRemoval  `json:"removals"`
	SettledPaymentIDs   []string        `json:"settledPaymentIds"`
	Outcome             string          `json:"outcome"`
}

type TraceBilateralGroup struct {
	BankIDs   []string       `json:"bankIds"`
	Candidate TraceCandidate `json:"candidate"`
}

type TraceIteration struct {
	Iteration           int64                 `json:"iteration"`
	RemainingPaymentIDs []string              `json:"remainingPaymentIds"`
	Multilateral        TraceCandidate        `json:"multilateral"`
	BilateralGroups     []TraceBilateralGroup `json:"bilateralGroups"`
	SettledPaymentIDs   []string              `json:"settledPaymentIds"`
	RemainingAfterIDs   []string              `json:"remainingAfterPaymentIds"`
}

type TraceDeadlineDecision struct {
	PaymentID string          `json:"paymentId"`
	Outcome   string          `json:"outcome"`
	Reason    string          `json:"reason"`
	Positions []TracePosition `json:"positions"`
}

type TraceDeadline struct {
	Fallback  []TraceDeadlineDecision `json:"fallback"`
	Breached  []TraceDeadlineDecision `json:"breached"`
	AtRisk    []TraceDeadlineDecision `json:"atRisk"`
	Decisions []TraceDeadlineDecision `json:"decisions"`
}

type TraceAccountSnapshot struct {
	AvailableBalance      int64 `json:"availableBalance"`
	ReservedBalance       int64 `json:"reservedBalance"`
	ReserveAccountBalance int64 `json:"reserveAccountBalance"`
	IntradayCreditLimit   int64 `json:"intradayCreditLimit"`
	IntradayCreditUsed    int64 `json:"intradayCreditUsed"`
	NetDebitCap           int64 `json:"netDebitCap"`
	CollateralValue       int64 `json:"collateralValue"`
}

type TraceAccount struct {
	BankID        string               `json:"bankId"`
	Before        TraceAccountSnapshot `json:"before"`
	After         TraceAccountSnapshot `json:"after"`
	NetOutflow    int64                `json:"netOutflow"`
	GrossOutgoing int64                `json:"grossOutgoing"`
	GrossIncoming int64                `json:"grossIncoming"`
}

type TraceLiquidity struct {
	Definition         string `json:"definition"`
	GrossSettledAmount int64  `json:"grossSettledAmount"`
	NetLiquidityUsed   int64  `json:"netLiquidityUsed"`
	LiquiditySaving    int64  `json:"liquiditySaving"`
}

// copyTraceStrings copies ids into a non-nil slice. Contract API schema
// validation rejects a null JSON value for an array field, so an empty
// settled/remaining set must marshal as [] rather than null.
func copyTraceStrings(ids []string) []string {
	result := make([]string, 0, len(ids))
	return append(result, ids...)
}

func traceOrderIDs(orders []settlementOrder) []string {
	ids := make([]string, 0, len(orders))
	for _, order := range orders {
		ids = append(ids, order.payment.PaymentID)
	}
	return ids
}

func traceOrders(orders []settlementOrder) []TraceOrder {
	result := make([]TraceOrder, 0, len(orders))
	for _, order := range orders {
		result = append(result, TraceOrder{
			PaymentID:      order.payment.PaymentID,
			PayerBankID:    order.payment.PayerBankID,
			PayeeBankID:    order.payment.PayeeBankID,
			Tier:           order.payment.Tier,
			Deadline:       order.payment.Deadline,
			Sequence:       order.payment.Sequence,
			Amount:         order.details.Amount,
			ReservedAmount: order.details.ReservedAmount,
		})
	}
	return result
}

func tracePositions(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
) []TracePosition {
	positions := calculatePositions(orders, accounts)
	bankIDs := make([]string, 0, len(positions))
	for bankID := range positions {
		bankIDs = append(bankIDs, bankID)
	}
	sort.Strings(bankIDs)
	result := make([]TracePosition, 0, len(bankIDs))
	for _, bankID := range bankIDs {
		position := positions[bankID]
		result = append(result, TracePosition{
			BankID:        bankID,
			NetOutflow:    position.NetOutflow,
			ReservedInSet: position.ReservedInSet,
			Capacity:      position.Capacity,
			Deficit:       position.Deficit,
		})
	}
	return result
}

func traceCandidate(
	initial []settlementOrder,
	candidate []settlementOrder,
	removals []TraceRemoval,
	accounts map[string]*BankSettlementAccount,
) TraceCandidate {
	if removals == nil {
		removals = []TraceRemoval{}
	}
	return TraceCandidate{
		CandidatePaymentIDs: traceOrderIDs(candidate),
		Feasible:            len(candidate) > 0 && isFeasible(candidate, accounts),
		InitialPositions:    tracePositions(initial, accounts),
		CandidatePositions:  tracePositions(candidate, accounts),
		Removals:            removals,
		SettledPaymentIDs:   []string{},
		Outcome:             "not-settled",
	}
}

func traceAccountSnapshot(account *BankSettlementAccount) TraceAccountSnapshot {
	if account == nil {
		return TraceAccountSnapshot{}
	}
	return TraceAccountSnapshot{
		AvailableBalance:      account.AvailableBalance,
		ReservedBalance:       account.ReservedBalance,
		ReserveAccountBalance: account.ReserveAccountBalance,
		IntradayCreditLimit:   account.IntradayCreditLimit,
		IntradayCreditUsed:    account.IntradayCreditUsed,
		NetDebitCap:           account.NetDebitCap,
		CollateralValue:       account.CollateralValue,
	}
}

func copyAccounts(
	accounts map[string]*BankSettlementAccount,
) map[string]BankSettlementAccount {
	result := make(map[string]BankSettlementAccount, len(accounts))
	for bankID, account := range accounts {
		if account != nil {
			result[bankID] = *account
		}
	}
	return result
}

func traceAccounts(
	before map[string]BankSettlementAccount,
	after map[string]*BankSettlementAccount,
	settled []settlementOrder,
) []TraceAccount {
	bankSet := map[string]bool{}
	for bankID := range before {
		bankSet[bankID] = true
	}
	for bankID := range after {
		bankSet[bankID] = true
	}
	bankIDs := make([]string, 0, len(bankSet))
	for bankID := range bankSet {
		bankIDs = append(bankIDs, bankID)
	}
	sort.Strings(bankIDs)

	result := make([]TraceAccount, 0, len(bankIDs))
	for _, bankID := range bankIDs {
		beforeAccount := before[bankID]
		account := TraceAccount{
			BankID: bankID,
			Before: traceAccountSnapshot(&beforeAccount),
			After:  traceAccountSnapshot(after[bankID]),
		}
		for _, order := range settled {
			if order.payment.PayerBankID == bankID {
				account.GrossOutgoing += order.details.Amount
				account.NetOutflow += order.details.Amount
			}
			if order.payment.PayeeBankID == bankID {
				account.GrossIncoming += order.details.Amount
				account.NetOutflow -= order.details.Amount
			}
		}
		result = append(result, account)
	}
	return result
}

func traceLiquidity(settled []settlementOrder) TraceLiquidity {
	var gross int64
	netByBank := map[string]int64{}
	for _, order := range settled {
		gross += order.details.Amount
		netByBank[order.payment.PayerBankID] += order.details.Amount
		netByBank[order.payment.PayeeBankID] -= order.details.Amount
	}
	var netUsed int64
	for _, netOutflow := range netByBank {
		if netOutflow > 0 {
			netUsed += netOutflow
		}
	}
	return TraceLiquidity{
		Definition:         "grossSettledAmount - sum(positive net outflows of settled orders)",
		GrossSettledAmount: gross,
		NetLiquidityUsed:   netUsed,
		LiquiditySaving:    gross - netUsed,
	}
}
