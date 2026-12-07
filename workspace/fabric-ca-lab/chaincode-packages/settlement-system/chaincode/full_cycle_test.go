package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

var testIBANs = map[string]string{
	"BankA": "IR480010000000000000000001",
	"BankB": "IR740020000000000000000001",
	"BankC": "IR030030000000000000000001",
	"BankD": "IR290040000000000000000001",
}

var testBankCodes = map[string]string{
	"BankA": "001",
	"BankB": "002",
	"BankC": "003",
	"BankD": "004",
}

func seedTestBanks(t *testing.T, stub *mockStub, bankIDs ...string) {
	t.Helper()
	for _, bankID := range bankIDs {
		seedBank(t, stub, BankProfile{
			BankID:        bankID,
			Name:          bankID,
			ShebaBankCode: testBankCodes[bankID],
			MSPID:         bankID + "MSP",
			Status:        BankStatusActive,
		})
	}
}

func seedTestAccount(
	t *testing.T,
	stub *mockStub,
	bankID string,
	availableBalance int64,
	intradayCreditLimit int64,
	intradayCreditUsed int64,
) {
	t.Helper()
	seedAccount(t, stub, BankSettlementAccount{
		BankID:                bankID,
		AvailableBalance:      availableBalance,
		ReserveAccountBalance: 1000,
		IntradayCreditLimit:   intradayCreditLimit,
		IntradayCreditUsed:    intradayCreditUsed,
		NetDebitCap:           1_000_000,
		CollateralValue:       intradayCreditLimit,
	})
}

func submitTestPayment(
	t *testing.T,
	stub *mockStub,
	payment Payment,
	amount int64,
	reservedAmount int64,
) *Payment {
	t.Helper()
	details := PaymentPrivateDetails{
		PaymentID:      payment.PaymentID,
		Amount:         amount,
		DebtorIBAN:     testIBANs[payment.PayerBankID],
		CreditorIBAN:   testIBANs[payment.PayeeBankID],
		ReservedAmount: reservedAmount,
	}
	data, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	stub.transient["paymentDetails"] = data
	contract := &PaymentContract{}
	result, err := contract.SubmitPayment(
		newMockContext(stub, payment.PayerBankID+"MSP"),
		payment.PaymentID,
		payment.PayerBankID,
		payment.PayeeBankID,
		string(payment.Tier),
		payment.RegisteredAt,
		payment.Deadline,
		payment.Sequence,
		payment.EarlySettlementAllowed,
	)
	if err != nil {
		t.Fatalf("SubmitPayment %s failed: %v", payment.PaymentID, err)
	}
	return result
}

func runTestCycle(
	t *testing.T,
	stub *mockStub,
	cycleID string,
	cycleTime int64,
	maxRemovals int64,
	snapshotIDs []string,
) *SettlementCycleResult {
	t.Helper()
	snapshotJSON, err := json.Marshal(snapshotIDs)
	if err != nil {
		t.Fatal(err)
	}
	contract := &SettlementContract{}
	result, err := contract.RunSettlementCycle(
		newMockContext(stub, centralBankMSPID),
		cycleID,
		cycleTime,
		maxRemovals,
		10,
		60,
		30,
		string(snapshotJSON),
	)
	if err != nil {
		t.Fatalf("RunSettlementCycle %s failed: %v", cycleID, err)
	}
	return result
}

func loadTestAccount(t *testing.T, stub *mockStub, bankID string) *BankSettlementAccount {
	t.Helper()
	account, err := loadAccount(newMockContext(stub, centralBankMSPID), bankID)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func assertStringSlice(t *testing.T, name string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestUrgentFeasiblePaymentSettlesImmediately(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 50, 60, 0)
	seedTestAccount(t, stub, "BankB", 10, 50, 20)

	payment := submitTestPayment(t, stub, Payment{
		PaymentID:    "P200",
		PayerBankID:  "BankA",
		PayeeBankID:  "BankB",
		Tier:         PaymentTierUrgent,
		RegisteredAt: 1000,
		Deadline:     1060,
		Sequence:     1,
	}, 100, 30)

	if payment.Status != PaymentStatusSettled {
		t.Fatalf("status = %s, want SETTLED", payment.Status)
	}
	if stub.eventName != eventPaymentSettled || string(stub.eventPayload) != "P200" {
		t.Fatalf("event = %s/%s, want PaymentSettled/P200", stub.eventName, stub.eventPayload)
	}
	if _, ok := stub.state[queueIndexKey(payment)]; ok {
		t.Fatal("settled urgent payment must not have a queue index")
	}

	accountA := loadTestAccount(t, stub, "BankA")
	if accountA.AvailableBalance != 0 || accountA.ReservedBalance != 0 ||
		accountA.IntradayCreditUsed != 50 {
		t.Fatalf("BankA account = %+v", accountA)
	}
	accountB := loadTestAccount(t, stub, "BankB")
	if accountB.AvailableBalance != 90 || accountB.IntradayCreditUsed != 0 {
		t.Fatalf("BankB account = %+v", accountB)
	}

	contract := &PaymentContract{}
	receipt, err := contract.GetPaymentReceipt(
		newMockContext(stub, "BankBMSP"),
		"P200",
	)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Amount != 100 || receipt.CreditorIBAN != testIBANs["BankB"] {
		t.Fatalf("receipt = %+v", receipt)
	}
}

func TestUrgentInfeasiblePaymentQueuesAndQueueQueryIsCentralOnly(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 20, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)

	payment := submitTestPayment(t, stub, Payment{
		PaymentID:    "P201",
		PayerBankID:  "BankA",
		PayeeBankID:  "BankB",
		Tier:         PaymentTierUrgent,
		RegisteredAt: 1000,
		Deadline:     1060,
		Sequence:     1,
	}, 100, 0)
	if payment.Status != PaymentStatusQueued {
		t.Fatalf("status = %s, want QUEUED", payment.Status)
	}
	if stub.eventName != eventPaymentQueued {
		t.Fatalf("event = %s, want PaymentQueued", stub.eventName)
	}

	contract := &SettlementContract{}
	ids, err := contract.GetQueuedPaymentIDs(newMockContext(stub, centralBankMSPID), 10)
	if err != nil {
		t.Fatal(err)
	}
	assertStringSlice(t, "queued IDs", ids, []string{"P201"})
	if _, err := contract.GetQueuedPaymentIDs(newMockContext(stub, "BankAMSP"), 10); err == nil {
		t.Fatal("non-central caller must not query the whole queue")
	}
}

func TestMultilateralCycleSkippedIDsAndIdempotency(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 50, 10, 0)
	seedTestAccount(t, stub, "BankB", 10, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "P401", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 1,
		EarlySettlementAllowed: true,
	}, 100, 30)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P402", PayerBankID: "BankB", PayeeBankID: "BankC",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 2,
		EarlySettlementAllowed: true,
	}, 80, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P403", PayerBankID: "BankC", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 3,
		EarlySettlementAllowed: true,
	}, 60, 0)

	snapshot := []string{"P401", "P402", "P403", "UNKNOWN", "P401"}
	result := runTestCycle(t, stub, "CYCLE-1", 1100, 10, snapshot)
	assertStringSlice(t, "settled", result.SettledPaymentIDs, []string{"P401", "P402", "P403"})
	assertStringSlice(t, "skipped", result.SkippedPaymentIDs, []string{"UNKNOWN"})
	assertStringSlice(t, "remaining", result.RemainingPaymentIDs, []string{})

	if got := loadTestAccount(t, stub, "BankA").AvailableBalance; got != 10 {
		t.Fatalf("BankA available = %d, want 10", got)
	}
	if got := loadTestAccount(t, stub, "BankB").AvailableBalance; got != 30 {
		t.Fatalf("BankB available = %d, want 30", got)
	}
	if got := loadTestAccount(t, stub, "BankC").AvailableBalance; got != 20 {
		t.Fatalf("BankC available = %d, want 20", got)
	}

	repeated := runTestCycle(t, stub, "CYCLE-1", 1100, 10, snapshot)
	assertStringSlice(t, "repeated settled", repeated.SettledPaymentIDs, result.SettledPaymentIDs)
	if got := loadTestAccount(t, stub, "BankA").AvailableBalance; got != 10 {
		t.Fatalf("idempotent retry changed BankA balance to %d", got)
	}

	snapshotJSON, _ := json.Marshal([]string{"P401"})
	contract := &SettlementContract{}
	if _, err := contract.RunSettlementCycle(
		newMockContext(stub, centralBankMSPID),
		"CYCLE-1", 1100, 10, 10, 60, 30, string(snapshotJSON),
	); err == nil {
		t.Fatal("reusing cycleId for a different request must fail")
	}
}

func TestPartialRemovalCycleLeavesRemovedOrderQueued(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 20, 0, 0)
	seedTestAccount(t, stub, "BankB", 80, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "P501", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 10000, Sequence: 1,
		EarlySettlementAllowed: true,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P502", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 2,
		EarlySettlementAllowed: true,
	}, 70, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P503", PayerBankID: "BankA", PayeeBankID: "BankC",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 9000, Sequence: 3,
		EarlySettlementAllowed: true,
	}, 60, 0)

	result := runTestCycle(t, stub, "CYCLE-PARTIAL", 1100, 10, []string{"P501", "P502", "P503"})
	assertStringSlice(t, "settled", result.SettledPaymentIDs, []string{"P502", "P503"})
	assertStringSlice(t, "remaining", result.RemainingPaymentIDs, []string{"P501"})

	payment, err := loadPayment(newMockContext(stub, centralBankMSPID), "P501")
	if err != nil {
		t.Fatal(err)
	}
	if payment.Status != PaymentStatusQueued {
		t.Fatalf("removed order status = %s, want QUEUED", payment.Status)
	}
}

func TestMultipleBilateralOffsettingAfterPartialRemovalFails(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 20, 0, 0)
	seedTestAccount(t, stub, "BankB", 20, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "P601", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 10000, Sequence: 1,
		EarlySettlementAllowed: true,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P602", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 9000, Sequence: 2,
		EarlySettlementAllowed: true,
	}, 90, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P603", PayerBankID: "BankA", PayeeBankID: "BankC",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 8000, Sequence: 3,
		EarlySettlementAllowed: true,
	}, 100, 0)

	result := runTestCycle(t, stub, "CYCLE-BILATERAL", 1100, 10, []string{"P601", "P602", "P603"})
	assertStringSlice(t, "settled", result.SettledPaymentIDs, []string{"P602", "P601"})
	assertStringSlice(t, "remaining", result.RemainingPaymentIDs, []string{"P603"})
	if got := loadTestAccount(t, stub, "BankA").AvailableBalance; got != 10 {
		t.Fatalf("BankA available = %d, want 10", got)
	}
	if got := loadTestAccount(t, stub, "BankB").AvailableBalance; got != 30 {
		t.Fatalf("BankB available = %d, want 30", got)
	}
}

func TestCycleRepeatsAfterBilateralProgressUnlocksAnotherPair(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 50, 0, 0)
	seedTestAccount(t, stub, "BankB", 10, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)

	payments := []struct {
		payment Payment
		amount  int64
	}{
		{Payment{PaymentID: "P701", PayerBankID: "BankB", PayeeBankID: "BankC", Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 2000, Sequence: 1, EarlySettlementAllowed: true}, 80},
		{Payment{PaymentID: "P702", PayerBankID: "BankC", PayeeBankID: "BankB", Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 2100, Sequence: 2, EarlySettlementAllowed: true}, 50},
		{Payment{PaymentID: "P703", PayerBankID: "BankA", PayeeBankID: "BankB", Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 2200, Sequence: 3, EarlySettlementAllowed: true}, 100},
		{Payment{PaymentID: "P704", PayerBankID: "BankB", PayeeBankID: "BankA", Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 2300, Sequence: 4, EarlySettlementAllowed: true}, 60},
		{Payment{PaymentID: "P705", PayerBankID: "BankC", PayeeBankID: "BankA", Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 10000, Sequence: 5, EarlySettlementAllowed: true}, 100},
	}
	for _, item := range payments {
		submitTestPayment(t, stub, item.payment, item.amount, 0)
	}

	// maxRemovals=0 forces the bilateral/repeat path instead of partial removal.
	result := runTestCycle(
		t, stub, "CYCLE-REPEAT", 1100, 0,
		[]string{"P701", "P702", "P703", "P704", "P705"},
	)
	assertStringSlice(t, "remaining", result.RemainingPaymentIDs, []string{"P705"})
	if len(result.SettledPaymentIDs) != 4 {
		t.Fatalf("settled = %v, want four payments", result.SettledPaymentIDs)
	}
	if result.Iterations < 2 {
		t.Fatalf("iterations = %d, want at least 2", result.Iterations)
	}
}

func TestDeadlineFallbackAtRiskThenBreach(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC", "BankD")
	seedTestAccount(t, stub, "BankA", 50, 60, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)
	seedTestAccount(t, stub, "BankD", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "P801", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 1,
		EarlySettlementAllowed: true,
	}, 100, 30)
	submitTestPayment(t, stub, Payment{
		PaymentID: "P802", PayerBankID: "BankC", PayeeBankID: "BankD",
		Tier: PaymentTierUrgent, RegisteredAt: 1000, Deadline: 1600, Sequence: 2,
	}, 100, 0)

	result := runTestCycle(t, stub, "CYCLE-DEADLINE-1", 1570, 10, []string{"P801", "P802"})
	assertStringSlice(t, "fallback", result.DeadlineFallbackPaymentIDs, []string{"P801"})
	assertStringSlice(t, "at risk", result.DeadlineAtRiskPaymentIDs, []string{"P802"})
	assertStringSlice(t, "remaining", result.RemainingPaymentIDs, []string{"P802"})

	result = runTestCycle(t, stub, "CYCLE-DEADLINE-2", 1600, 10, []string{"P802"})
	assertStringSlice(t, "breached", result.DeadlineBreachedPaymentIDs, []string{"P802"})
	payment, err := loadPayment(newMockContext(stub, centralBankMSPID), "P802")
	if err != nil {
		t.Fatal(err)
	}
	if payment.Status != PaymentStatusQueued || !payment.DeadlineBreached ||
		payment.DeadlineBreachedAt != 1600 {
		t.Fatalf("breached payment = %+v", payment)
	}
}

func TestQueueQueryPriorityOrder(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 0, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "PBATCH", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 5000, Sequence: 1,
	}, 10, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "PNEAR", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 2,
	}, 10, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "PURGENT", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierUrgent, RegisteredAt: 1000, Deadline: 1060, Sequence: 3,
	}, 10, 0)

	contract := &SettlementContract{}
	ids, err := contract.GetQueuedPaymentIDs(newMockContext(stub, centralBankMSPID), 10)
	if err != nil {
		t.Fatal(err)
	}
	assertStringSlice(t, "queue order", ids, []string{"PURGENT", "PNEAR", "PBATCH"})
}

func TestPaymentPrivacyAndCancellationAccess(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 50, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)

	submitTestPayment(t, stub, Payment{
		PaymentID: "P900", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 1600, Sequence: 1,
	}, 100, 30)

	contract := &PaymentContract{}
	if _, err := contract.GetPaymentDetails(newMockContext(stub, "BankBMSP"), "P900"); err == nil {
		t.Fatal("payee must not read payer private details")
	}
	if _, err := contract.GetPayment(newMockContext(stub, "BankCMSP"), "P900"); err == nil {
		t.Fatal("unrelated bank must not read payment metadata")
	}
	if err := contract.CancelPayment(newMockContext(stub, "BankBMSP"), "P900"); err == nil {
		t.Fatal("payee must not cancel payer payment")
	}
	if err := contract.CancelPayment(newMockContext(stub, centralBankMSPID), "P900"); err == nil {
		t.Fatal("central bank must not cancel payer payment in this policy")
	}
	if err := contract.CancelPayment(newMockContext(stub, "BankAMSP"), "P900"); err != nil {
		t.Fatal(err)
	}
	account := loadTestAccount(t, stub, "BankA")
	if account.AvailableBalance != 50 || account.ReservedBalance != 0 {
		t.Fatalf("reserve was not released: %+v", account)
	}
	if stub.eventName != eventPaymentCancelled {
		t.Fatalf("event = %s, want PaymentCancelled", stub.eventName)
	}
}

func TestLiquidityRequestApprovalAndCollateralLimit(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA")
	seedAccount(t, stub, BankSettlementAccount{
		BankID:                "BankA",
		AvailableBalance:      10,
		ReserveAccountBalance: 100,
		IntradayCreditLimit:   20,
		NetDebitCap:           100,
		CollateralValue:       50,
	})

	contract := &LiquidityContract{}
	request := LiquidityRequest{
		RequestID: "L1", BankID: "BankA",
		Type: LiquidityTransferFromReserve, Amount: 40, CreatedAt: 1000,
	}
	data, _ := json.Marshal(request)
	stub.transient["liquidityRequest"] = data
	if err := contract.RequestLiquidity(newMockContext(stub, "BankBMSP"), "L1", "BankA"); err == nil {
		t.Fatal("another bank must not request liquidity for BankA")
	}
	if err := contract.RequestLiquidity(newMockContext(stub, "BankAMSP"), "L1", "BankA"); err != nil {
		t.Fatal(err)
	}
	if err := contract.ApproveLiquidityRequest(
		newMockContext(stub, "BankAMSP"), "L1", "BankA", 1100,
	); err == nil {
		t.Fatal("bank must not approve its own liquidity request")
	}
	if err := contract.ApproveLiquidityRequest(
		newMockContext(stub, centralBankMSPID), "L1", "BankA", 1100,
	); err != nil {
		t.Fatal(err)
	}
	account := loadTestAccount(t, stub, "BankA")
	if account.AvailableBalance != 50 || account.ReserveAccountBalance != 60 {
		t.Fatalf("reserve transfer account = %+v", account)
	}

	request = LiquidityRequest{
		RequestID: "L2", BankID: "BankA",
		Type: LiquidityIntradayCredit, Amount: 31, CreatedAt: 1200,
	}
	data, _ = json.Marshal(request)
	stub.transient["liquidityRequest"] = data
	if err := contract.RequestLiquidity(newMockContext(stub, "BankAMSP"), "L2", "BankA"); err != nil {
		t.Fatal(err)
	}
	if err := contract.ApproveLiquidityRequest(
		newMockContext(stub, centralBankMSPID), "L2", "BankA", 1300,
	); err == nil {
		t.Fatal("credit above collateral must not be approved")
	}
	if err := contract.RejectLiquidityRequest(
		newMockContext(stub, centralBankMSPID), "L2", "BankA", 1300,
	); err != nil {
		t.Fatal(err)
	}
}

func TestAdmissionRejectsInvalidIBANAndMissingAccount(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 100, 0, 0)
	// BankB account intentionally missing.
	details := PaymentPrivateDetails{
		PaymentID: "PBAD", Amount: 10,
		DebtorIBAN: testIBANs["BankA"], CreditorIBAN: testIBANs["BankB"],
	}
	data, _ := json.Marshal(details)
	stub.transient["paymentDetails"] = data
	contract := &PaymentContract{}
	if _, err := contract.SubmitPayment(
		newMockContext(stub, "BankAMSP"),
		"PBAD", "BankA", "BankB", "NEAR_INSTANT", 1000, 1600, 1, true,
	); err == nil {
		t.Fatal("missing payee account must reject admission")
	}

	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	details.CreditorIBAN = "IR000020000000000000000001"
	data, _ = json.Marshal(details)
	stub.transient["paymentDetails"] = data
	if _, err := contract.SubmitPayment(
		newMockContext(stub, "BankAMSP"),
		"PBAD", "BankA", "BankB", "NEAR_INSTANT", 1000, 1600, 1, true,
	); err == nil {
		t.Fatal("invalid IBAN check digits must reject admission")
	}
}

func TestHeapPriorityAndGraphReciprocalPairs(t *testing.T) {
	orders := []settlementOrder{
		testOrder("PB", "BankA", "BankB", 10, 0, PaymentTierBatch, 5000, 1),
		testOrder("PN", "BankA", "BankB", 10, 0, PaymentTierNearInstant, 1600, 2),
		testOrder("PU", "BankB", "BankA", 10, 0, PaymentTierUrgent, 1060, 3),
		testOrder("PC", "BankA", "BankC", 10, 0, PaymentTierNearInstant, 1500, 4),
	}
	sortOrders(orders)
	got := []string{}
	for _, order := range orders {
		got = append(got, order.payment.PaymentID)
	}
	assertStringSlice(t, "heap order", got, []string{"PU", "PC", "PN", "PB"})

	groups := reciprocalBankPairGroups(orders)
	if len(groups) != 1 || groups[0].Pair != [2]string{"BankA", "BankB"} {
		t.Fatalf("reciprocal groups = %+v", groups)
	}
}

func TestCycleParameterCapsAndBackwardsTime(t *testing.T) {
	stub := newMockStub()
	contract := &SettlementContract{}
	if _, err := contract.RunSettlementCycle(
		newMockContext(stub, centralBankMSPID),
		"C1", 1000, 1001, 10, 60, 30, "[]",
	); err == nil {
		t.Fatal("maxRemovals above cap must fail")
	}
	if _, err := contract.RunSettlementCycle(
		newMockContext(stub, centralBankMSPID),
		"C1", 1000, 10, 10, 60, 30, "[]",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := contract.RunSettlementCycle(
		newMockContext(stub, centralBankMSPID),
		"C2", 999, 10, 10, 60, 30, "[]",
	); err == nil {
		t.Fatal("backwards cycleTime must fail")
	}
}
