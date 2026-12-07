package main

import "testing"

func testOrder(
	paymentID string,
	payerBankID string,
	payeeBankID string,
	amount int64,
	reservedAmount int64,
	tier PaymentTier,
	deadline int64,
	sequence int64,
) settlementOrder {
	return settlementOrder{
		payment: &Payment{
			PaymentID:   paymentID,
			PayerBankID: payerBankID,
			PayeeBankID: payeeBankID,
			Tier:        tier,
			Status:      PaymentStatusQueued,
			Deadline:    deadline,
			Sequence:    sequence,
		},
		details: &PaymentPrivateDetails{
			PaymentID:      paymentID,
			Amount:         amount,
			ReservedAmount: reservedAmount,
		},
	}
}

func testAccount(bankID string, availableBalance int64) *BankSettlementAccount {
	return &BankSettlementAccount{
		BankID:           bankID,
		AvailableBalance: availableBalance,
		NetDebitCap:      1_000_000,
	}
}

func TestMultilateralOffsettingIsFeasible(t *testing.T) {
	orders := []settlementOrder{
		testOrder("P1", "BankA", "BankB", 100, 0, PaymentTierNearInstant, 1000, 1),
		testOrder("P2", "BankB", "BankC", 80, 0, PaymentTierNearInstant, 1000, 2),
		testOrder("P3", "BankC", "BankA", 60, 0, PaymentTierNearInstant, 1000, 3),
	}
	accounts := map[string]*BankSettlementAccount{
		"BankA": testAccount("BankA", 50),
		"BankB": testAccount("BankB", 10),
		"BankC": testAccount("BankC", 10),
	}

	if !isFeasible(orders, accounts) {
		t.Fatal("multilateral cycle should be feasible through offsetting")
	}
}

func TestOnlyReserveInsideCandidateCountsAsCapacity(t *testing.T) {
	accountA := testAccount("BankA", 20)
	accountA.ReservedBalance = 30
	accountA.IntradayCreditLimit = 10
	accounts := map[string]*BankSettlementAccount{
		"BankA": accountA,
		"BankB": testAccount("BankB", 0),
	}

	withReserve := []settlementOrder{
		testOrder("P1", "BankA", "BankB", 60, 30, PaymentTierBatch, 1000, 1),
	}
	if !isFeasible(withReserve, accounts) {
		t.Fatal("available balance, in-set reserve and unused credit should cover 60")
	}

	withoutReserve := []settlementOrder{
		testOrder("P2", "BankA", "BankB", 60, 0, PaymentTierBatch, 1000, 2),
	}
	if isFeasible(withoutReserve, accounts) {
		t.Fatal("reserve belonging to an order outside the candidate must not count")
	}
}

func TestPartialRemovalDropsLowPriorityOrder(t *testing.T) {
	orders := []settlementOrder{
		testOrder("P1", "BankA", "BankB", 100, 0, PaymentTierNearInstant, 1000, 1),
		testOrder("P2", "BankB", "BankC", 80, 0, PaymentTierNearInstant, 1000, 2),
		testOrder("P3", "BankC", "BankA", 60, 0, PaymentTierNearInstant, 1000, 3),
		testOrder("P4", "BankA", "BankC", 40, 0, PaymentTierBatch, 2000, 4),
	}
	accounts := map[string]*BankSettlementAccount{
		"BankA": testAccount("BankA", 50),
		"BankB": testAccount("BankB", 10),
		"BankC": testAccount("BankC", 10),
	}

	candidate := reduceToFeasible(orders, accounts, 0, 10)
	if len(candidate) != 3 || !isFeasible(candidate, accounts) {
		t.Fatalf("expected three feasible orders after partial removal, got %d", len(candidate))
	}
	for _, order := range candidate {
		if order.payment.PaymentID == "P4" {
			t.Fatal("low-priority P4 should have been removed from the candidate")
		}
	}
}

func TestUrgentOrderIsProtectedFromPartialRemoval(t *testing.T) {
	orders := []settlementOrder{
		testOrder("P1", "BankA", "BankB", 100, 0, PaymentTierUrgent, 1000, 1),
	}
	accounts := map[string]*BankSettlementAccount{
		"BankA": testAccount("BankA", 50),
		"BankB": testAccount("BankB", 0),
	}

	candidate := reduceToFeasible(orders, accounts, 0, 10)
	if len(candidate) != 1 || isFeasible(candidate, accounts) {
		t.Fatal("infeasible urgent order must stay queued rather than be removed")
	}
}

func TestNetDebitCapCanBlockOtherwiseLiquidCandidate(t *testing.T) {
	accountA := testAccount("BankA", 150)
	accountA.NetDebitCap = 120
	orders := []settlementOrder{
		testOrder("P1", "BankA", "BankB", 140, 0, PaymentTierBatch, 1000, 1),
	}
	accounts := map[string]*BankSettlementAccount{
		"BankA": accountA,
		"BankB": testAccount("BankB", 0),
	}

	if isFeasible(orders, accounts) {
		t.Fatal("net debit cap should block a candidate above the cap")
	}
}
