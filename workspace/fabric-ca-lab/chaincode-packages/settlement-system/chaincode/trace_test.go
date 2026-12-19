package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSettlementCycleTraceOffsettingAndSkipped(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 0, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-P1", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 1,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-P2", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 2,
	}, 100, 0)

	result := runTestCycle(t, stub, "TRACE-C1", 1100, 10,
		[]string{"TRACE-P1", "TRACE-P2", "TRACE-P1", "TRACE-MISSING"})
	if result.Trace == nil {
		t.Fatal("trace is nil")
	}
	if result.Trace.Source != "chaincode" || result.Trace.Version != 1 {
		t.Fatalf("trace source/version = %s/%d", result.Trace.Source, result.Trace.Version)
	}
	assertStringSlice(t, "eligible", result.Trace.EligiblePaymentIDs, []string{"TRACE-P1", "TRACE-P2"})
	assertStringSlice(t, "settled", result.Trace.SettledPaymentIDs, []string{"TRACE-P1", "TRACE-P2"})
	if len(result.Trace.Skipped) != 2 ||
		result.Trace.Skipped[0].Reason != "duplicate-snapshot-id" ||
		result.Trace.Skipped[1].Reason != "not-found" {
		t.Fatalf("skipped trace = %+v", result.Trace.Skipped)
	}
	assertStringSlice(t, "result skipped", result.SkippedPaymentIDs, []string{"TRACE-MISSING"})
	if len(result.Trace.Iterations) != 1 ||
		result.Trace.Iterations[0].Multilateral.Outcome != "settled" {
		t.Fatalf("iterations = %+v", result.Trace.Iterations)
	}
	if result.Trace.Liquidity.GrossSettledAmount != 200 ||
		result.Trace.Liquidity.NetLiquidityUsed != 0 ||
		result.Trace.Liquidity.LiquiditySaving != 200 {
		t.Fatalf("liquidity = %+v", result.Trace.Liquidity)
	}
	if len(result.Trace.Accounts) != 2 ||
		result.Trace.Accounts[0].Before.AvailableBalance != 0 ||
		result.Trace.Accounts[0].After.AvailableBalance != 0 {
		t.Fatalf("accounts = %+v", result.Trace.Accounts)
	}
	data, err := json.Marshal(result.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testIBANs["BankA"]) || strings.Contains(string(data), "iban") {
		t.Fatalf("trace leaked IBAN data: %s", data)
	}
}

// Regression: empty settled/remaining sets must marshal as JSON arrays, not
// null; Fabric contract-api schema validation rejects null for array fields
// and the endorsement of a cycle that settled nothing (or everything) failed.
func TestSettlementCycleTraceEmptySetsMarshalAsArrays(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB")
	seedTestAccount(t, stub, "BankA", 1000, 0, 0)
	seedTestAccount(t, stub, "BankB", 1000, 0, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-E1", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierBatch, RegisteredAt: 1000, Deadline: 2000, Sequence: 1,
	}, 100, 0)

	// Batch order before its deadline is skipped: nothing eligible, nothing
	// settled, nothing remaining.
	result := runTestCycle(t, stub, "TRACE-CE1", 1100, 10, []string{"TRACE-E1"})
	if result.Trace == nil {
		t.Fatal("trace is nil")
	}
	if len(result.Trace.Skipped) != 1 ||
		result.Trace.Skipped[0].Reason != "batch-before-deadline" {
		t.Fatalf("skipped = %+v", result.Trace.Skipped)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		`"settledPaymentIds":[]`, `"remainingPaymentIds":[]`,
		`"eligiblePaymentIds":[]`, `"priorityOrder":[]`, `"iterations":[]`,
	} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("marshaled result missing %s: %s", field, data)
		}
	}
	if strings.Contains(string(data), ":null") {
		t.Fatalf("marshaled result contains null: %s", data)
	}

	// Everything settled: remaining set is empty and must still be [].
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-E2", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 2,
	}, 100, 0)
	result = runTestCycle(t, stub, "TRACE-CE2", 2100, 10,
		[]string{"TRACE-E1", "TRACE-E2"})
	assertStringSlice(t, "settled", result.Trace.SettledPaymentIDs,
		[]string{"TRACE-E2", "TRACE-E1"})
	data, err = json.Marshal(result.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"remainingPaymentIds":[]`) ||
		strings.Contains(string(data), ":null") {
		t.Fatalf("all-settled trace marshaled with null/empty mismatch: %s", data)
	}
}

func TestSettlementCycleTracePartialRemoval(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 10, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-R1", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 1,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-R2", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 2,
	}, 90, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-R3", PayerBankID: "BankA", PayeeBankID: "BankC",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 3,
	}, 50, 0)

	result := runTestCycle(t, stub, "TRACE-C2", 1100, 10,
		[]string{"TRACE-R1", "TRACE-R2", "TRACE-R3"})
	if result.Trace == nil || len(result.Trace.Iterations) != 2 {
		t.Fatalf("trace = %+v", result.Trace)
	}
	removals := result.Trace.Iterations[0].Multilateral.Removals
	if len(removals) != 1 || removals[0].PaymentID != "TRACE-R3" ||
		removals[0].DeficitBankID != "BankA" ||
		removals[0].DeficitBefore != 50 || removals[0].DeficitAfter != 0 {
		t.Fatalf("removals = %+v", removals)
	}
	if result.Trace.Iterations[0].Multilateral.Outcome != "settled" {
		t.Fatalf("multilateral = %+v", result.Trace.Iterations[0].Multilateral)
	}
}

func TestSettlementCycleTraceBilateralGroup(t *testing.T) {
	stub := newMockStub()
	seedTestBanks(t, stub, "BankA", "BankB", "BankC")
	seedTestAccount(t, stub, "BankA", 0, 0, 0)
	seedTestAccount(t, stub, "BankB", 0, 0, 0)
	seedTestAccount(t, stub, "BankC", 0, 0, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-B1", PayerBankID: "BankA", PayeeBankID: "BankB",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 1,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-B2", PayerBankID: "BankB", PayeeBankID: "BankA",
		Tier: PaymentTierNearInstant, RegisteredAt: 1000, Deadline: 2000, Sequence: 2,
	}, 100, 0)
	submitTestPayment(t, stub, Payment{
		PaymentID: "TRACE-B3", PayerBankID: "BankA", PayeeBankID: "BankC",
		Tier: PaymentTierUrgent, RegisteredAt: 1000, Deadline: 2000, Sequence: 3,
	}, 100, 0)

	result := runTestCycle(t, stub, "TRACE-C3", 1100, 10,
		[]string{"TRACE-B1", "TRACE-B2", "TRACE-B3"})
	if result.Trace == nil || len(result.Trace.Iterations) == 0 {
		t.Fatalf("trace = %+v", result.Trace)
	}
	groups := result.Trace.Iterations[0].BilateralGroups
	if len(groups) != 1 || groups[0].Candidate.Outcome != "settled" {
		t.Fatalf("bilateral groups = %+v", groups)
	}
	assertStringSlice(t, "settled", result.Trace.SettledPaymentIDs,
		[]string{"TRACE-B1", "TRACE-B2"})
	assertStringSlice(t, "remaining", result.Trace.RemainingPaymentIDs,
		[]string{"TRACE-B3"})
}
