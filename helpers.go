package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

func bankKey(bankID string) string {
	return "BANK~" + bankID
}

func accountKey(bankID string) string {
	return "ACCOUNT~" + bankID
}

func paymentKey(paymentID string) string {
	return "PAYMENT~" + paymentID
}

func paymentDetailsKey(paymentID string) string {
	return "PAYMENT_DETAILS~" + paymentID
}

func liquidityRequestKey(requestID string) string {
	return "LIQUIDITY_REQUEST~" + requestID
}

func queueIndexKey(payment *Payment) string {
	return fmt.Sprintf(
		"QUEUE~QUEUED~%s~%012d~%s",
		payment.Tier,
		payment.Sequence,
		payment.PaymentID,
	)
}

func accountCollection(bankID string) string {
	return "accountCollection" + bankID
}

func paymentCollection(bankID string) string {
	return "paymentCollection" + bankID
}

func liquidityCollection(bankID string) string {
	return "liquidityCollection" + bankID
}

func validateID(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s must not be empty", name)
	}
	for _, r := range value {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') &&
			(r < '0' || r > '9') && r != '-' && r != '_' {
			return fmt.Errorf("%s contains an unsupported character", name)
		}
	}
	return nil
}

func callerMSPID(ctx contractapi.TransactionContextInterface) (string, error) {
	return ctx.GetClientIdentity().GetMSPID()
}

func requireCentralBank(ctx contractapi.TransactionContextInterface) error {
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return err
	}
	if mspID != centralBankMSPID {
		return fmt.Errorf("only the central bank may call this function")
	}
	return nil
}

func loadBank(ctx contractapi.TransactionContextInterface, bankID string) (*BankProfile, error) {
	data, err := ctx.GetStub().GetState(bankKey(bankID))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("bank %s does not exist", bankID)
	}
	var bank BankProfile
	if err := json.Unmarshal(data, &bank); err != nil {
		return nil, err
	}
	return &bank, nil
}

func requireBankOrCentralBank(
	ctx contractapi.TransactionContextInterface,
	bankID string,
) (*BankProfile, error) {
	bank, err := loadBank(ctx, bankID)
	if err != nil {
		return nil, err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return nil, err
	}
	if mspID != centralBankMSPID && mspID != bank.MSPID {
		return nil, fmt.Errorf("caller is not authorized for bank %s", bankID)
	}
	return bank, nil
}

func requireActiveBank(ctx contractapi.TransactionContextInterface, bankID string) (*BankProfile, error) {
	bank, err := loadBank(ctx, bankID)
	if err != nil {
		return nil, err
	}
	if bank.Status != BankStatusActive {
		return nil, fmt.Errorf("bank %s is not active", bankID)
	}
	return bank, nil
}

func loadAccount(ctx contractapi.TransactionContextInterface, bankID string) (*BankSettlementAccount, error) {
	data, err := ctx.GetStub().GetPrivateData(accountCollection(bankID), accountKey(bankID))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("settlement account for bank %s does not exist", bankID)
	}
	var account BankSettlementAccount
	if err := json.Unmarshal(data, &account); err != nil {
		return nil, err
	}
	return &account, nil
}

func saveAccount(ctx contractapi.TransactionContextInterface, account *BankSettlementAccount) error {
	data, err := json.Marshal(account)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutPrivateData(
		accountCollection(account.BankID),
		accountKey(account.BankID),
		data,
	)
}

func loadPayment(ctx contractapi.TransactionContextInterface, paymentID string) (*Payment, error) {
	data, err := ctx.GetStub().GetState(paymentKey(paymentID))
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("payment %s does not exist", paymentID)
	}
	var payment Payment
	if err := json.Unmarshal(data, &payment); err != nil {
		return nil, err
	}
	return &payment, nil
}

func savePayment(ctx contractapi.TransactionContextInterface, payment *Payment) error {
	data, err := json.Marshal(payment)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutState(paymentKey(payment.PaymentID), data)
}

func loadPaymentDetails(
	ctx contractapi.TransactionContextInterface,
	payment *Payment,
) (*PaymentPrivateDetails, error) {
	data, err := ctx.GetStub().GetPrivateData(
		paymentCollection(payment.PayerBankID),
		paymentDetailsKey(payment.PaymentID),
	)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("private details for payment %s do not exist", payment.PaymentID)
	}
	var details PaymentPrivateDetails
	if err := json.Unmarshal(data, &details); err != nil {
		return nil, err
	}
	return &details, nil
}

func transientJSON(
	ctx contractapi.TransactionContextInterface,
	key string,
	target interface{},
) error {
	transient, err := ctx.GetStub().GetTransient()
	if err != nil {
		return err
	}
	data, ok := transient[key]
	if !ok || len(data) == 0 {
		return fmt.Errorf("transient field %s is required", key)
	}
	return json.Unmarshal(data, target)
}

func validateAccount(account *BankSettlementAccount) error {
	if err := validateID("bankId", account.BankID); err != nil {
		return err
	}
	values := []int64{
		account.AvailableBalance,
		account.ReservedBalance,
		account.ReserveAccountBalance,
		account.IntradayCreditLimit,
		account.IntradayCreditUsed,
		account.NetDebitCap,
		account.CollateralValue,
	}
	for _, value := range values {
		if value < 0 {
			return fmt.Errorf("account values must not be negative")
		}
	}
	if account.IntradayCreditUsed > account.IntradayCreditLimit {
		return fmt.Errorf("intraday credit used exceeds its limit")
	}
	return nil
}

func normalizeTier(tier string) (PaymentTier, error) {
	switch PaymentTier(strings.ToUpper(tier)) {
	case PaymentTierUrgent, PaymentTierNearInstant, PaymentTierBatch:
		return PaymentTier(strings.ToUpper(tier)), nil
	default:
		return "", fmt.Errorf("unsupported payment tier %s", tier)
	}
}
