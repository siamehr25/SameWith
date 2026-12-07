package main

import "testing"

type stage02Scenario struct {
	Name     string                  `json:"name"`
	Accounts []BankSettlementAccount `json:"accounts"`
	Payments []struct {
		PaymentID      string      `json:"paymentId"`
		PayerBankID    string      `json:"payerBankId"`
		PayeeBankID    string      `json:"payeeBankId"`
		Amount         int64       `json:"amount"`
		ReservedAmount int64       `json:"reservedAmount"`
		Tier           PaymentTier `json:"tier"`
		Deadline       int64       `json:"deadline"`
		Sequence       int64       `json:"sequence"`
	} `json:"payments"`
	Expected struct {
		Feasible            bool             `json:"feasible"`
		NetOutflows         map[string]int64 `json:"netOutflows"`
		LiquidityCapacities map[string]int64 `json:"liquidityCapacities"`
		Deficits            map[string]int64 `json:"deficits"`
	} `json:"expected"`
}

func TestStage02LiquidityFeasibilityScenarios(t *testing.T) {
	var fixture struct {
		Scenarios []stage02Scenario `json:"scenarios"`
	}
	readJSONFile(t, "testdata/stage02_liquidity_feasibility.json", &fixture)
	if len(fixture.Scenarios) != 3 {
		t.Fatalf("scenario count = %d, want 3", len(fixture.Scenarios))
	}

	for _, scenario := range fixture.Scenarios {
		scenario := scenario
		t.Run(scenario.Name, func(t *testing.T) {
			accounts := make(map[string]*BankSettlementAccount, len(scenario.Accounts))
			for _, account := range scenario.Accounts {
				account := account
				accounts[account.BankID] = &account
			}

			orders := make([]settlementOrder, 0, len(scenario.Payments))
			for _, payment := range scenario.Payments {
				orders = append(orders, testOrder(
					payment.PaymentID,
					payment.PayerBankID,
					payment.PayeeBankID,
					payment.Amount,
					payment.ReservedAmount,
					payment.Tier,
					payment.Deadline,
					payment.Sequence,
				))
			}

			if got := isFeasible(orders, accounts); got != scenario.Expected.Feasible {
				t.Fatalf("isFeasible = %v, want %v", got, scenario.Expected.Feasible)
			}

			net := netOutflows(orders)
			for bankID, want := range scenario.Expected.NetOutflows {
				if got := net[bankID]; got != want {
					t.Errorf("%s netOutflow = %d, want %d", bankID, got, want)
				}
			}
			for bankID, want := range scenario.Expected.LiquidityCapacities {
				if got := liquidityCapacity(bankID, orders, accounts); got != want {
					t.Errorf("%s liquidityCapacity = %d, want %d", bankID, got, want)
				}
			}
			for bankID, want := range scenario.Expected.Deficits {
				if got := bankDeficit(bankID, orders, accounts); got != want {
					t.Errorf("%s deficit = %d, want %d", bankID, got, want)
				}
			}
		})
	}
}
