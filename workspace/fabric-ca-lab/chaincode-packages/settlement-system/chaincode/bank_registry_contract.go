package main

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// BankRegistryContract stores public bank metadata only.
type BankRegistryContract struct {
	contractapi.Contract
}

func (c *BankRegistryContract) RegisterBank(
	ctx contractapi.TransactionContextInterface,
	bankID string,
	name string,
	shebaBankCode string,
	mspID string,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	if err := validateID("bankId", bankID); err != nil {
		return err
	}
	if name == "" || len(name) > 128 {
		return fmt.Errorf("name is required and must not exceed 128 characters")
	}
	if len(shebaBankCode) != 3 {
		return fmt.Errorf("shebaBankCode must contain exactly three digits")
	}
	for _, r := range shebaBankCode {
		if r < '0' || r > '9' {
			return fmt.Errorf("shebaBankCode must contain exactly three digits")
		}
	}
	if err := validateID("mspId", mspID); err != nil {
		return err
	}

	existing, err := ctx.GetStub().GetState(bankKey(bankID))
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf("bank %s already exists", bankID)
	}

	bank := BankProfile{
		BankID:        bankID,
		Name:          name,
		ShebaBankCode: shebaBankCode,
		MSPID:         mspID,
		Status:        BankStatusActive,
	}
	data, err := json.Marshal(bank)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutState(bankKey(bankID), data)
}

func (c *BankRegistryContract) UpdateBankStatus(
	ctx contractapi.TransactionContextInterface,
	bankID string,
	status string,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	bank, err := loadBank(ctx, bankID)
	if err != nil {
		return err
	}
	switch BankStatus(status) {
	case BankStatusActive, BankStatusSuspended:
		bank.Status = BankStatus(status)
	default:
		return fmt.Errorf("unsupported bank status %s", status)
	}
	data, err := json.Marshal(bank)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutState(bankKey(bankID), data)
}

func (c *BankRegistryContract) GetBank(
	ctx contractapi.TransactionContextInterface,
	bankID string,
) (*BankProfile, error) {
	return loadBank(ctx, bankID)
}
