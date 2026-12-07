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

func paymentReceiptKey(paymentID string) string {
	return "PAYMENT_RECEIPT~" + paymentID
}

func liquidityRequestKey(requestID string) string {
	return "LIQUIDITY_REQUEST~" + requestID
}

func cycleKey(cycleID string) string {
	return "CYCLE~" + cycleID
}

// The queue index is ordered by tier rank, deadline, sequence and payment ID.
// A range scan therefore returns the highest-priority queued payments first.
func queueIndexKey(payment *Payment) string {
	return fmt.Sprintf(
		"QUEUE~QUEUED~%d~%012d~%012d~%s",
		tierRank(payment.Tier),
		payment.Deadline,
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
	if len(value) > 64 {
		return fmt.Errorf("%s is too long", name)
	}
	for _, r := range value {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') &&
			(r < '0' || r > '9') && r != '-' && r != '_' {
			return fmt.Errorf("%s contains an unsupported character", name)
		}
	}
	return nil
}

func validateTimestamp(name string, value int64) error {
	if value < 0 || value > maxTimestamp {
		return fmt.Errorf("%s is out of range", name)
	}
	return nil
}

func validateMonetaryValue(name string, value int64) error {
	if value < 0 || value > maxMonetaryValue {
		return fmt.Errorf("%s is out of range", name)
	}
	return nil
}

// validateIranianIBAN checks the Sheba format, ISO 13616 mod-97 check digits
// and the three-digit bank code embedded in the IBAN.
func validateIranianIBAN(name, iban, expectedBankCode string) error {
	if len(iban) != 26 || !strings.HasPrefix(iban, "IR") {
		return fmt.Errorf("%s must be a 26-character Iranian IBAN", name)
	}
	for _, r := range iban[2:] {
		if r < '0' || r > '9' {
			return fmt.Errorf("%s must contain digits after IR", name)
		}
	}
	if iban[4:7] != expectedBankCode {
		return fmt.Errorf("%s bank code does not match the selected bank", name)
	}

	// Move country and check digits to the end. I=18 and R=27.
	rearranged := iban[4:] + "1827" + iban[2:4]
	remainder := 0
	for _, r := range rearranged {
		remainder = (remainder*10 + int(r-'0')) % 97
	}
	if remainder != 1 {
		return fmt.Errorf("%s has invalid check digits", name)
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
	if err := validateID("bankId", bankID); err != nil {
		return nil, err
	}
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
	if account.BankID != bankID {
		return nil, fmt.Errorf("settlement account bankId does not match %s", bankID)
	}
	if err := validateAccount(&account); err != nil {
		return nil, err
	}
	return &account, nil
}

func saveAccount(ctx contractapi.TransactionContextInterface, account *BankSettlementAccount) error {
	if err := validateAccount(account); err != nil {
		return err
	}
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
	if err := validateID("paymentId", paymentID); err != nil {
		return nil, err
	}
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
	if details.PaymentID != payment.PaymentID || details.Amount <= 0 ||
		details.Amount > maxMonetaryValue || details.ReservedAmount < 0 ||
		details.ReservedAmount > details.Amount {
		return nil, fmt.Errorf("private details for payment %s are inconsistent", payment.PaymentID)
	}
	return &details, nil
}

func savePaymentDetails(
	ctx contractapi.TransactionContextInterface,
	payerBankID string,
	details *PaymentPrivateDetails,
) error {
	data, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutPrivateData(
		paymentCollection(payerBankID),
		paymentDetailsKey(details.PaymentID),
		data,
	)
}

func savePaymentReceipt(
	ctx contractapi.TransactionContextInterface,
	receipt *PaymentReceipt,
) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutPrivateData(
		paymentCollection(receipt.PayeeBankID),
		paymentReceiptKey(receipt.PaymentID),
		data,
	)
}

func loadPaymentReceipt(
	ctx contractapi.TransactionContextInterface,
	payment *Payment,
) (*PaymentReceipt, error) {
	data, err := ctx.GetStub().GetPrivateData(
		paymentCollection(payment.PayeeBankID),
		paymentReceiptKey(payment.PaymentID),
	)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("receipt for payment %s does not exist", payment.PaymentID)
	}
	var receipt PaymentReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, err
	}
	return &receipt, nil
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
	values := map[string]int64{
		"availableBalance":      account.AvailableBalance,
		"reservedBalance":       account.ReservedBalance,
		"reserveAccountBalance": account.ReserveAccountBalance,
		"intradayCreditLimit":   account.IntradayCreditLimit,
		"intradayCreditUsed":    account.IntradayCreditUsed,
		"netDebitCap":           account.NetDebitCap,
		"collateralValue":       account.CollateralValue,
	}
	for name, value := range values {
		if err := validateMonetaryValue(name, value); err != nil {
			return err
		}
	}
	if account.IntradayCreditUsed > account.IntradayCreditLimit {
		return fmt.Errorf("intraday credit used exceeds its limit")
	}
	if account.IntradayCreditLimit > account.CollateralValue {
		return fmt.Errorf("intraday credit limit exceeds collateral value")
	}
	return nil
}

func normalizeTier(tier string) (PaymentTier, error) {
	normalized := PaymentTier(strings.ToUpper(tier))
	switch normalized {
	case PaymentTierUrgent, PaymentTierNearInstant, PaymentTierBatch:
		return normalized, nil
	default:
		return "", fmt.Errorf("unsupported payment tier %s", tier)
	}
}

func tierRank(tier PaymentTier) int {
	switch tier {
	case PaymentTierUrgent:
		return 0
	case PaymentTierNearInstant:
		return 1
	default:
		return 2
	}
}
