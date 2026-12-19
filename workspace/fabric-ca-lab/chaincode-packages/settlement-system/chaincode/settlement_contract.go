package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// SettlementContract is executed only by the central bank. Its peer is the
// only endorser that can read every bank's private account/payment data.
type SettlementContract struct {
	contractapi.Contract
}

// GetQueuedPaymentIDs returns queued payment IDs in priority order. The
// external scheduler uses it to build a snapshot; chaincode revalidates every
// ID again inside RunSettlementCycle.
func (c *SettlementContract) GetQueuedPaymentIDs(
	ctx contractapi.TransactionContextInterface,
	limit int64,
) ([]string, error) {
	if err := requireCentralBank(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > maxSnapshotSize {
		return nil, fmt.Errorf("limit must be between 1 and %d", maxSnapshotSize)
	}

	iterator, err := ctx.GetStub().GetStateByRange("QUEUE~QUEUED~", "QUEUE~QUEUED~\uffff")
	if err != nil {
		return nil, err
	}
	defer iterator.Close()

	paymentIDs := []string{}
	for iterator.HasNext() && int64(len(paymentIDs)) < limit {
		kv, err := iterator.Next()
		if err != nil {
			return nil, err
		}
		paymentIDs = append(paymentIDs, string(kv.Value))
	}
	return paymentIDs, nil
}

// RunSettlementCycle applies, in order:
//  1. multilateral all-or-nothing offsetting;
//  2. partial removal when the whole candidate is infeasible;
//  3. multiple-bilateral offsetting on reciprocal bank pairs;
//  4. repetition on the remainder while progress is made;
//  5. gross deadline fallback for orders at their safety-margin trigger;
//  6. atomic account/status/receipt finalisation in this transaction.
func (c *SettlementContract) RunSettlementCycle(
	ctx contractapi.TransactionContextInterface,
	cycleID string,
	cycleTime int64,
	maxRemovals int64,
	maxIterations int64,
	nearDeadlineWindow int64,
	deadlineSafetyMargin int64,
	snapshotIDsJSON string,
) (*SettlementCycleResult, error) {
	if err := requireCentralBank(ctx); err != nil {
		return nil, err
	}
	if err := validateID("cycleId", cycleID); err != nil {
		return nil, err
	}
	if err := validateTimestamp("cycleTime", cycleTime); err != nil {
		return nil, err
	}
	if maxRemovals < 0 || maxRemovals > maxRemovalsCap {
		return nil, fmt.Errorf("maxRemovals is out of range")
	}
	if maxIterations <= 0 || maxIterations > maxIterationsCap {
		return nil, fmt.Errorf("maxIterations is out of range")
	}
	if nearDeadlineWindow < 0 || nearDeadlineWindow > maxCycleWindowSeconds {
		return nil, fmt.Errorf("nearDeadlineWindow is out of range")
	}
	if deadlineSafetyMargin < 0 || deadlineSafetyMargin > maxCycleWindowSeconds {
		return nil, fmt.Errorf("deadlineSafetyMargin is out of range")
	}

	var snapshotIDs []string
	if err := json.Unmarshal([]byte(snapshotIDsJSON), &snapshotIDs); err != nil {
		return nil, fmt.Errorf("snapshotIds must be a JSON array: %w", err)
	}
	if len(snapshotIDs) > maxSnapshotSize {
		return nil, fmt.Errorf("snapshot exceeds %d payment IDs", maxSnapshotSize)
	}

	request := SettlementCycleRecord{
		CycleID:              cycleID,
		CycleTime:            cycleTime,
		MaxRemovals:          maxRemovals,
		MaxIterations:        maxIterations,
		NearDeadlineWindow:   nearDeadlineWindow,
		DeadlineSafetyMargin: deadlineSafetyMargin,
		SnapshotIDs:          append([]string(nil), snapshotIDs...),
	}
	if existing, err := loadCycleRecord(ctx, cycleID); err != nil {
		return nil, err
	} else if existing != nil {
		if !sameCycleRequest(existing, &request) {
			return nil, fmt.Errorf("cycleId %s was already used for a different request", cycleID)
		}
		result := existing.Result
		if err := ctx.GetStub().SetEvent(eventSettlementCycleComplete, []byte(cycleID)); err != nil {
			return nil, err
		}
		return &result, nil
	}

	if err := checkCycleTime(ctx, cycleTime); err != nil {
		return nil, err
	}

	orders, accounts, skippedIDs, skippedTrace, err := loadEligibleOrders(ctx, snapshotIDs, cycleTime)
	if err != nil {
		return nil, err
	}
	sortOrders(orders)
	accountsBefore := copyAccounts(accounts)
	cycleTrace := &SettlementCycleTrace{
		Version:            1,
		Source:             "chaincode",
		SnapshotPaymentIDs: append([]string(nil), snapshotIDs...),
		EligiblePaymentIDs: traceOrderIDs(orders),
		Skipped:            skippedTrace,
		PriorityOrder:      traceOrders(orders),
		Iterations:         []TraceIteration{},
		Deadline: TraceDeadline{
			Fallback:  []TraceDeadlineDecision{},
			Breached:  []TraceDeadlineDecision{},
			AtRisk:    []TraceDeadlineDecision{},
			Decisions: []TraceDeadlineDecision{},
		},
	}
	if cycleTrace.SnapshotPaymentIDs == nil {
		cycleTrace.SnapshotPaymentIDs = []string{}
	}

	remaining := orders
	settledOrders := []settlementOrder{}
	settledIDs := []string{}
	deadlineFallbackIDs := []string{}
	deadlineBreachedIDs := []string{}
	deadlineAtRiskIDs := []string{}
	touchedAccounts := map[string]bool{}
	var iterations int64

	recordSettlement := func(candidate []settlementOrder) {
		settledOrders = append(settledOrders, candidate...)
		for _, order := range candidate {
			settledIDs = append(settledIDs, order.payment.PaymentID)
			touchedAccounts[order.payment.PayerBankID] = true
			touchedAccounts[order.payment.PayeeBankID] = true
		}
	}

	for iteration := int64(0); iteration < maxIterations && len(remaining) > 0; iteration++ {
		iterations++
		iterationTrace := TraceIteration{
			Iteration:           iterations,
			RemainingPaymentIDs: traceOrderIDs(remaining),
			BilateralGroups:     []TraceBilateralGroup{},
			SettledPaymentIDs:   []string{},
		}
		settledBeforeIteration := len(settledIDs)
		candidate, removals := reduceToFeasibleWithTrace(
			remaining,
			accounts,
			cycleTime,
			maxRemovals,
			nearDeadlineWindow,
		)
		iterationTrace.Multilateral = traceCandidate(remaining, candidate, removals, accounts)
		if len(candidate) > 0 && isFeasible(candidate, accounts) {
			if err := settleCandidate(ctx, candidate, accounts, cycleID, cycleTime); err != nil {
				return nil, err
			}
			recordSettlement(candidate)
			remaining = removeOrders(remaining, candidate)
			iterationTrace.Multilateral.SettledPaymentIDs = traceOrderIDs(candidate)
			iterationTrace.Multilateral.Outcome = "settled"
			iterationTrace.SettledPaymentIDs = append([]string(nil), settledIDs[settledBeforeIteration:]...)
			iterationTrace.RemainingAfterIDs = traceOrderIDs(remaining)
			cycleTrace.Iterations = append(cycleTrace.Iterations, iterationTrace)
			continue
		}
		if len(candidate) == 0 {
			iterationTrace.Multilateral.Outcome = "empty-candidate"
		} else {
			iterationTrace.Multilateral.Outcome = "infeasible"
		}

		bilateralProgress := false
		for _, group := range reciprocalBankPairGroups(remaining) {
			pairOrders := ordersBetweenBanks(remaining, group.Pair[0], group.Pair[1])
			groupTrace := TraceBilateralGroup{
				BankIDs: []string{group.Pair[0], group.Pair[1]},
			}
			if !hasReciprocalOrders(pairOrders, group.Pair) {
				groupTrace.Candidate = traceCandidate(pairOrders, []settlementOrder{}, nil, accounts)
				groupTrace.Candidate.Outcome = "skipped-nonreciprocal"
				iterationTrace.BilateralGroups = append(iterationTrace.BilateralGroups, groupTrace)
				continue
			}
			pairCandidate, pairRemovals := reduceToFeasibleWithTrace(
				pairOrders,
				accounts,
				cycleTime,
				maxRemovals,
				nearDeadlineWindow,
			)
			groupTrace.Candidate = traceCandidate(pairOrders, pairCandidate, pairRemovals, accounts)
			if len(pairCandidate) == 0 || !isFeasible(pairCandidate, accounts) {
				if len(pairCandidate) == 0 {
					groupTrace.Candidate.Outcome = "empty-candidate"
				} else {
					groupTrace.Candidate.Outcome = "infeasible"
				}
				iterationTrace.BilateralGroups = append(iterationTrace.BilateralGroups, groupTrace)
				continue
			}
			if err := settleCandidate(ctx, pairCandidate, accounts, cycleID, cycleTime); err != nil {
				return nil, err
			}
			recordSettlement(pairCandidate)
			remaining = removeOrders(remaining, pairCandidate)
			groupTrace.Candidate.SettledPaymentIDs = traceOrderIDs(pairCandidate)
			groupTrace.Candidate.Outcome = "settled"
			iterationTrace.BilateralGroups = append(iterationTrace.BilateralGroups, groupTrace)
			bilateralProgress = true
		}
		iterationTrace.SettledPaymentIDs = append([]string(nil), settledIDs[settledBeforeIteration:]...)
		iterationTrace.RemainingAfterIDs = traceOrderIDs(remaining)
		cycleTrace.Iterations = append(cycleTrace.Iterations, iterationTrace)
		if !bilateralProgress {
			break
		}
	}

	// Deadline fallback: do not wait for a future offsetting order once the
	// safety-margin trigger is reached. If liquidity/cap still blocks the
	// payment, it stays QUEUED; no partial settlement or negative balance is
	// created. A passed deadline is recorded for evaluation and operations.
	sortOrders(remaining)
	for _, order := range append([]settlementOrder(nil), remaining...) {
		if !deadlineFallbackDue(order, cycleTime, deadlineSafetyMargin) {
			continue
		}
		single := []settlementOrder{order}
		decision := TraceDeadlineDecision{
			PaymentID: order.payment.PaymentID,
			Positions: tracePositions(single, accounts),
		}
		if isFeasible(single, accounts) {
			if err := settleCandidate(ctx, single, accounts, cycleID, cycleTime); err != nil {
				return nil, err
			}
			recordSettlement(single)
			deadlineFallbackIDs = append(deadlineFallbackIDs, order.payment.PaymentID)
			remaining = removeOrders(remaining, single)
			decision.Outcome = "fallback-settled"
			decision.Reason = "deadline-safety-margin-reached-and-gross-feasible"
			cycleTrace.Deadline.Fallback = append(cycleTrace.Deadline.Fallback, decision)
			cycleTrace.Deadline.Decisions = append(cycleTrace.Deadline.Decisions, decision)
			continue
		}
		if cycleTime >= order.payment.Deadline {
			decision.Outcome = "breached"
			decision.Reason = "deadline-passed-and-gross-infeasible"
			cycleTrace.Deadline.Breached = append(cycleTrace.Deadline.Breached, decision)
			cycleTrace.Deadline.Decisions = append(cycleTrace.Deadline.Decisions, decision)
			deadlineBreachedIDs = append(deadlineBreachedIDs, order.payment.PaymentID)
			if !order.payment.DeadlineBreached {
				order.payment.DeadlineBreached = true
				order.payment.DeadlineBreachedAt = cycleTime
				if err := savePayment(ctx, order.payment); err != nil {
					return nil, err
				}
			}
		} else {
			decision.Outcome = "at-risk"
			decision.Reason = "deadline-safety-margin-reached-and-gross-infeasible"
			cycleTrace.Deadline.AtRisk = append(cycleTrace.Deadline.AtRisk, decision)
			cycleTrace.Deadline.Decisions = append(cycleTrace.Deadline.Decisions, decision)
			deadlineAtRiskIDs = append(deadlineAtRiskIDs, order.payment.PaymentID)
		}
	}

	touchedBankIDs := make([]string, 0, len(touchedAccounts))
	for bankID := range touchedAccounts {
		touchedBankIDs = append(touchedBankIDs, bankID)
	}
	sort.Strings(touchedBankIDs)
	for _, bankID := range touchedBankIDs {
		if err := saveAccount(ctx, accounts[bankID]); err != nil {
			return nil, err
		}
	}

	sortOrders(remaining)
	remainingIDs := make([]string, 0, len(remaining))
	for _, order := range remaining {
		remainingIDs = append(remainingIDs, order.payment.PaymentID)
	}

	cycleTrace.SettledPaymentIDs = append([]string(nil), settledIDs...)
	cycleTrace.RemainingPaymentIDs = append([]string(nil), remainingIDs...)
	cycleTrace.Accounts = traceAccounts(accountsBefore, accounts, settledOrders)
	cycleTrace.Liquidity = traceLiquidity(settledOrders)

	result := SettlementCycleResult{
		CycleID:                    cycleID,
		CycleTime:                  cycleTime,
		SettledPaymentIDs:          settledIDs,
		RemainingPaymentIDs:        remainingIDs,
		SkippedPaymentIDs:          skippedIDs,
		DeadlineFallbackPaymentIDs: deadlineFallbackIDs,
		DeadlineBreachedPaymentIDs: deadlineBreachedIDs,
		DeadlineAtRiskPaymentIDs:   deadlineAtRiskIDs,
		Iterations:                 iterations,
		Trace:                      cycleTrace,
	}
	request.Result = result
	if err := saveCycleRecord(ctx, &request); err != nil {
		return nil, err
	}
	if err := storeCycleTime(ctx, cycleTime); err != nil {
		return nil, err
	}
	if err := ctx.GetStub().SetEvent(eventSettlementCycleComplete, []byte(cycleID)); err != nil {
		return nil, err
	}
	return &result, nil
}

func hasReciprocalOrders(orders []settlementOrder, pair [2]string) bool {
	hasFirstToSecond := false
	hasSecondToFirst := false
	for _, order := range orders {
		if order.payment.PayerBankID == pair[0] && order.payment.PayeeBankID == pair[1] {
			hasFirstToSecond = true
		}
		if order.payment.PayerBankID == pair[1] && order.payment.PayeeBankID == pair[0] {
			hasSecondToFirst = true
		}
	}
	return hasFirstToSecond && hasSecondToFirst
}

func loadCycleRecord(
	ctx contractapi.TransactionContextInterface,
	cycleID string,
) (*SettlementCycleRecord, error) {
	data, err := ctx.GetStub().GetState(cycleKey(cycleID))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil
	}
	var record SettlementCycleRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, err
	}
	return &record, nil
}

func saveCycleRecord(
	ctx contractapi.TransactionContextInterface,
	record *SettlementCycleRecord,
) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutState(cycleKey(record.CycleID), data)
}

func sameCycleRequest(left, right *SettlementCycleRecord) bool {
	if left.CycleID != right.CycleID || left.CycleTime != right.CycleTime ||
		left.MaxRemovals != right.MaxRemovals || left.MaxIterations != right.MaxIterations ||
		left.NearDeadlineWindow != right.NearDeadlineWindow ||
		left.DeadlineSafetyMargin != right.DeadlineSafetyMargin ||
		len(left.SnapshotIDs) != len(right.SnapshotIDs) {
		return false
	}
	for i := range left.SnapshotIDs {
		if left.SnapshotIDs[i] != right.SnapshotIDs[i] {
			return false
		}
	}
	return true
}

func checkCycleTime(
	ctx contractapi.TransactionContextInterface,
	cycleTime int64,
) error {
	data, err := ctx.GetStub().GetState("SYSTEM~LAST_CYCLE_TIME")
	if err != nil {
		return err
	}
	if data == nil {
		return nil
	}
	lastCycleTime, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return err
	}
	if cycleTime < lastCycleTime {
		return fmt.Errorf("cycleTime must not move backwards")
	}
	return nil
}

func storeCycleTime(
	ctx contractapi.TransactionContextInterface,
	cycleTime int64,
) error {
	return ctx.GetStub().PutState(
		"SYSTEM~LAST_CYCLE_TIME",
		[]byte(strconv.FormatInt(cycleTime, 10)),
	)
}

func loadEligibleOrders(
	ctx contractapi.TransactionContextInterface,
	snapshotIDs []string,
	cycleTime int64,
) ([]settlementOrder, map[string]*BankSettlementAccount, []string, []TraceSkippedPayment, error) {
	seen := map[string]bool{}
	orders := []settlementOrder{}
	skippedIDs := []string{}
	skippedTrace := []TraceSkippedPayment{}
	accounts := map[string]*BankSettlementAccount{}
	skip := func(paymentID, reason string, includeInResult bool) {
		if includeInResult {
			skippedIDs = append(skippedIDs, paymentID)
		}
		skippedTrace = append(skippedTrace, TraceSkippedPayment{
			PaymentID: paymentID,
			Reason:    reason,
		})
	}

	loadAccountOnce := func(bankID string) error {
		if _, ok := accounts[bankID]; ok {
			return nil
		}
		account, err := loadAccount(ctx, bankID)
		if err != nil {
			return err
		}
		accounts[bankID] = account
		return nil
	}

	for _, paymentID := range snapshotIDs {
		if seen[paymentID] {
			skip(paymentID, "duplicate-snapshot-id", false)
			continue
		}
		seen[paymentID] = true

		if err := validateID("paymentId", paymentID); err != nil {
			skip(paymentID, "invalid-payment-id", true)
			continue
		}
		data, err := ctx.GetStub().GetState(paymentKey(paymentID))
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if data == nil {
			skip(paymentID, "not-found", true)
			continue
		}
		var payment Payment
		if err := json.Unmarshal(data, &payment); err != nil {
			return nil, nil, nil, nil, err
		}

		if payment.Status != PaymentStatusQueued {
			skip(paymentID, "not-queued", true)
			continue
		}
		if cycleTime < payment.RegisteredAt {
			skip(paymentID, "registered-in-future", true)
			continue
		}
		// Urgent and near-instant orders may offset before their deadline.
		// Batch orders wait for their deadline unless early settlement is
		// explicitly allowed.
		if payment.Tier == PaymentTierBatch &&
			!payment.EarlySettlementAllowed && cycleTime < payment.Deadline {
			skip(paymentID, "batch-before-deadline", true)
			continue
		}

		payer, err := loadBank(ctx, payment.PayerBankID)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		payee, err := loadBank(ctx, payment.PayeeBankID)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if payer.Status != BankStatusActive {
			skip(paymentID, "payer-bank-inactive", true)
			continue
		}
		if payee.Status != BankStatusActive {
			skip(paymentID, "payee-bank-inactive", true)
			continue
		}

		paymentCopy := payment
		details, err := loadPaymentDetails(ctx, &paymentCopy)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if err := loadAccountOnce(payment.PayerBankID); err != nil {
			return nil, nil, nil, nil, err
		}
		if err := loadAccountOnce(payment.PayeeBankID); err != nil {
			return nil, nil, nil, nil, err
		}
		orders = append(orders, settlementOrder{payment: &paymentCopy, details: details})
	}
	return orders, accounts, skippedIDs, skippedTrace, nil
}

// settleCandidate applies one feasible candidate to working account objects
// and writes payment statuses, queue deletions and payee receipts. Callers
// save touched accounts in the same Fabric transaction, so the whole result
// commits or none of it does.
func settleCandidate(
	ctx contractapi.TransactionContextInterface,
	candidate []settlementOrder,
	accounts map[string]*BankSettlementAccount,
	cycleID string,
	cycleTime int64,
) error {
	if len(candidate) == 0 {
		return fmt.Errorf("settlement candidate must not be empty")
	}
	for _, order := range candidate {
		if order.payment.Status != PaymentStatusQueued {
			return fmt.Errorf("payment %s is not queued", order.payment.PaymentID)
		}
	}
	if !isFeasible(candidate, accounts) {
		return fmt.Errorf("settlement candidate is not feasible")
	}

	positions := calculatePositions(candidate, accounts)
	bankIDs := make([]string, 0, len(positions))
	for bankID := range positions {
		bankIDs = append(bankIDs, bankID)
	}
	sort.Strings(bankIDs)

	updatedAccounts := map[string]BankSettlementAccount{}
	for _, bankID := range bankIDs {
		account := accounts[bankID]
		if account == nil {
			return fmt.Errorf("settlement account for bank %s does not exist", bankID)
		}
		position := positions[bankID]
		if position.ReservedInSet > account.ReservedBalance {
			return fmt.Errorf("reserved balance for bank %s is inconsistent", bankID)
		}

		updated := *account
		ownFunds := updated.AvailableBalance + position.ReservedInSet
		updated.ReservedBalance -= position.ReservedInSet

		if position.NetOutflow >= 0 {
			if position.NetOutflow <= ownFunds {
				updated.AvailableBalance = ownFunds - position.NetOutflow
			} else {
				updated.AvailableBalance = 0
				updated.IntradayCreditUsed += position.NetOutflow - ownFunds
			}
		} else {
			inflow := -position.NetOutflow
			repaid := inflow
			if repaid > updated.IntradayCreditUsed {
				repaid = updated.IntradayCreditUsed
			}
			updated.IntradayCreditUsed -= repaid
			updated.AvailableBalance = ownFunds + inflow - repaid
		}
		if err := validateAccount(&updated); err != nil {
			return err
		}
		updatedAccounts[bankID] = updated
	}
	for _, bankID := range bankIDs {
		updated := updatedAccounts[bankID]
		*accounts[bankID] = updated
	}

	for _, order := range candidate {
		receipt := PaymentReceipt{
			PaymentID:         order.payment.PaymentID,
			PayerBankID:       order.payment.PayerBankID,
			PayeeBankID:       order.payment.PayeeBankID,
			Amount:            order.details.Amount,
			CreditorIBAN:      order.details.CreditorIBAN,
			SettlementCycleID: cycleID,
			SettledAt:         cycleTime,
		}
		if err := savePaymentReceipt(ctx, &receipt); err != nil {
			return err
		}
		if err := ctx.GetStub().DelState(queueIndexKey(order.payment)); err != nil {
			return err
		}
		order.payment.Status = PaymentStatusSettled
		order.payment.SettlementCycleID = cycleID
		order.payment.SettledAt = cycleTime
		if err := savePayment(ctx, order.payment); err != nil {
			return err
		}
	}
	return nil
}
