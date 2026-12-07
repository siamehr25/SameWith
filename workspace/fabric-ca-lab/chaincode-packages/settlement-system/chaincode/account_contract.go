package main

import (
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// AccountContract manages each bank's private settlement account.
// The account collection endorsement policy must require CentralBankMSP.peer,
// so the owning bank can read its account but cannot validly update it alone.
type AccountContract struct {
	contractapi.Contract
}

// CreateSettlementAccount expects the complete account JSON in transient
// field "account". Sensitive values are never public transaction arguments.
func (c *AccountContract) CreateSettlementAccount(
	ctx contractapi.TransactionContextInterface,
	bankID string,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	if _, err := loadBank(ctx, bankID); err != nil {
		return err
	}

	var account BankSettlementAccount
	if err := transientJSON(ctx, "account", &account); err != nil {
		return err
	}
	if account.BankID != bankID {
		return fmt.Errorf("transient account bankId does not match %s", bankID)
	}
	if err := validateAccount(&account); err != nil {
		return err
	}

	existing, err := ctx.GetStub().GetPrivateData(
		accountCollection(bankID),
		accountKey(bankID),
	)
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf("settlement account for bank %s already exists", bankID)
	}
	return saveAccount(ctx, &account)
}

func (c *AccountContract) GetSettlementAccount(
	ctx contractapi.TransactionContextInterface,
	bankID string,
) (*BankSettlementAccount, error) {
	if _, err := requireBankOrCentralBank(ctx, bankID); err != nil {
		return nil, err
	}
	return loadAccount(ctx, bankID)
}

// UpdateLimits expects AccountLimits JSON in transient field "limits".
func (c *AccountContract) UpdateLimits(
	ctx contractapi.TransactionContextInterface,
	bankID string,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	account, err := loadAccount(ctx, bankID)
	if err != nil {
		return err
	}
	var limits AccountLimits
	if err := transientJSON(ctx, "limits", &limits); err != nil {
		return err
	}
	account.IntradayCreditLimit = limits.IntradayCreditLimit
	account.NetDebitCap = limits.NetDebitCap
	account.CollateralValue = limits.CollateralValue
	if err := validateAccount(account); err != nil {
		return err
	}
	return saveAccount(ctx, account)
}
