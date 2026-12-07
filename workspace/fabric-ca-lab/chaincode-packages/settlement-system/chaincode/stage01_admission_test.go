package main

import (
	"encoding/json"
	"testing"
)

type stage01Scenario struct {
	Name          string                  `json:"name"`
	CallerMSPID   string                  `json:"callerMspId"`
	Banks         []BankProfile           `json:"banks"`
	Accounts      []BankSettlementAccount `json:"accounts"`
	Payment       Payment                 `json:"payment"`
	PaymentDetail PaymentPrivateDetails   `json:"paymentDetails"`
	Expected      struct {
		Status           PaymentStatus `json:"status"`
		QueueKey         string        `json:"queueKey"`
		AvailableBalance int64         `json:"availableBalance"`
		ReservedBalance  int64         `json:"reservedBalance"`
	} `json:"expected"`
}

func loadStage01Scenario(t *testing.T) stage01Scenario {
	t.Helper()
	var scenario stage01Scenario
	readJSONFile(t, "testdata/stage01_admission.json", &scenario)
	return scenario
}

func seedStage01Scenario(t *testing.T, scenario stage01Scenario) *mockStub {
	t.Helper()
	stub := newMockStub()
	for _, bank := range scenario.Banks {
		seedBank(t, stub, bank)
	}
	for _, account := range scenario.Accounts {
		seedAccount(t, stub, account)
	}
	details, err := json.Marshal(scenario.PaymentDetail)
	if err != nil {
		t.Fatal(err)
	}
	stub.transient["paymentDetails"] = details
	return stub
}

func submitScenarioPayment(
	ctx *mockTransactionContext,
	scenario stage01Scenario,
) error {
	contract := &PaymentContract{}
	payment := scenario.Payment
	_, err := contract.SubmitPayment(
		ctx,
		payment.PaymentID,
		payment.PayerBankID,
		payment.PayeeBankID,
		string(payment.Tier),
		payment.RegisteredAt,
		payment.Deadline,
		payment.Sequence,
		payment.EarlySettlementAllowed,
	)
	return err
}

func TestStage01AdmissionAndClassification(t *testing.T) {
	scenario := loadStage01Scenario(t)
	stub := seedStage01Scenario(t, scenario)
	ctx := newMockContext(stub, scenario.CallerMSPID)

	if err := submitScenarioPayment(ctx, scenario); err != nil {
		t.Fatalf("SubmitPayment failed: %v", err)
	}

	contract := &PaymentContract{}
	payment, err := contract.GetPayment(ctx, scenario.Payment.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if payment.Status != scenario.Expected.Status {
		t.Fatalf("status = %s, want %s", payment.Status, scenario.Expected.Status)
	}
	if payment.Tier != PaymentTierNearInstant {
		t.Fatalf("tier = %s, want %s", payment.Tier, PaymentTierNearInstant)
	}
	if _, ok := stub.state[scenario.Expected.QueueKey]; !ok {
		t.Fatalf("queue key %s was not created", scenario.Expected.QueueKey)
	}

	details, err := contract.GetPaymentDetails(ctx, scenario.Payment.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if details.Amount != scenario.PaymentDetail.Amount {
		t.Fatalf("private amount = %d, want %d", details.Amount, scenario.PaymentDetail.Amount)
	}

	account, err := loadAccount(ctx, scenario.Payment.PayerBankID)
	if err != nil {
		t.Fatal(err)
	}
	if account.AvailableBalance != scenario.Expected.AvailableBalance {
		t.Fatalf(
			"availableBalance = %d, want %d",
			account.AvailableBalance,
			scenario.Expected.AvailableBalance,
		)
	}
	if account.ReservedBalance != scenario.Expected.ReservedBalance {
		t.Fatalf(
			"reservedBalance = %d, want %d",
			account.ReservedBalance,
			scenario.Expected.ReservedBalance,
		)
	}
}

func TestStage01RejectsPaymentSubmittedForAnotherBank(t *testing.T) {
	scenario := loadStage01Scenario(t)
	stub := seedStage01Scenario(t, scenario)
	ctx := newMockContext(stub, "BankBMSP")

	if err := submitScenarioPayment(ctx, scenario); err == nil {
		t.Fatal("BankB must not submit a payment whose payer is BankA")
	}
}

func TestStage01RejectsDuplicatePaymentID(t *testing.T) {
	scenario := loadStage01Scenario(t)
	stub := seedStage01Scenario(t, scenario)
	ctx := newMockContext(stub, scenario.CallerMSPID)

	if err := submitScenarioPayment(ctx, scenario); err != nil {
		t.Fatal(err)
	}
	if err := submitScenarioPayment(ctx, scenario); err == nil {
		t.Fatal("duplicate payment ID must be rejected")
	}
}
