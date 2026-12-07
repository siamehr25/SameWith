package main

import (
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// PaymentContract registers public payment metadata and private payment
// details. Amount and IBANs arrive through transient field "paymentDetails".
//
// A feasible URGENT payment is settled gross in the admission transaction.
// Because that writes both banks' private accounts, the transaction must be
// endorsed by the central bank peer; the payer's signed identity is still
// checked in chaincode. An infeasible urgent payment remains QUEUED.
type PaymentContract struct {
	contractapi.Contract
}

func (c *PaymentContract) SubmitPayment(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
	payerBankID string,
	payeeBankID string,
	tier string,
	registeredAt int64,
	deadline int64,
	sequence int64,
	earlySettlementAllowed bool,
) (*Payment, error) {
	if err := validateID("paymentId", paymentID); err != nil {
		return nil, err
	}
	if err := validateID("payerBankId", payerBankID); err != nil {
		return nil, err
	}
	if err := validateID("payeeBankId", payeeBankID); err != nil {
		return nil, err
	}
	if payerBankID == payeeBankID {
		return nil, fmt.Errorf("payer and payee banks must differ")
	}

	payer, err := requireActiveBank(ctx, payerBankID)
	if err != nil {
		return nil, err
	}
	payee, err := requireActiveBank(ctx, payeeBankID)
	if err != nil {
		return nil, err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return nil, err
	}
	if mspID != payer.MSPID {
		return nil, fmt.Errorf("a bank may submit payments only for itself")
	}

	normalizedTier, err := normalizeTier(tier)
	if err != nil {
		return nil, err
	}
	if err := validateTimestamp("registeredAt", registeredAt); err != nil {
		return nil, err
	}
	if err := validateTimestamp("deadline", deadline); err != nil {
		return nil, err
	}
	if deadline < registeredAt {
		return nil, fmt.Errorf("deadline must not be before registeredAt")
	}
	if sequence < 0 || sequence > maxSequence {
		return nil, fmt.Errorf("sequence is out of range")
	}

	existing, err := ctx.GetStub().GetState(paymentKey(paymentID))
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, fmt.Errorf("payment %s already exists", paymentID)
	}

	var details PaymentPrivateDetails
	if err := transientJSON(ctx, "paymentDetails", &details); err != nil {
		return nil, err
	}
	if details.PaymentID != paymentID {
		return nil, fmt.Errorf("transient paymentId does not match %s", paymentID)
	}
	if details.Amount <= 0 || details.Amount > maxMonetaryValue {
		return nil, fmt.Errorf("amount is out of range")
	}
	if len(details.Description) > 256 {
		return nil, fmt.Errorf("description is too long")
	}
	if err := validateIranianIBAN("debtorIban", details.DebtorIBAN, payer.ShebaBankCode); err != nil {
		return nil, err
	}
	if err := validateIranianIBAN("creditorIban", details.CreditorIBAN, payee.ShebaBankCode); err != nil {
		return nil, err
	}
	if details.ReservedAmount < 0 || details.ReservedAmount > details.Amount {
		return nil, fmt.Errorf("reservedAmount must be between zero and amount")
	}

	payerAccount, err := loadAccount(ctx, payerBankID)
	if err != nil {
		return nil, err
	}
	payeeAccount, err := loadAccount(ctx, payeeBankID)
	if err != nil {
		return nil, err
	}
	if payerAccount.AvailableBalance < details.ReservedAmount {
		return nil, fmt.Errorf("available balance is insufficient for the requested reserve")
	}
	payerAccount.AvailableBalance -= details.ReservedAmount
	payerAccount.ReservedBalance += details.ReservedAmount
	if err := validateAccount(payerAccount); err != nil {
		return nil, err
	}

	payment := Payment{
		PaymentID:              paymentID,
		PayerBankID:            payerBankID,
		PayeeBankID:            payeeBankID,
		Tier:                   normalizedTier,
		Status:                 PaymentStatusQueued,
		RegisteredAt:           registeredAt,
		Deadline:               deadline,
		Sequence:               sequence,
		EarlySettlementAllowed: earlySettlementAllowed,
	}

	if err := savePaymentDetails(ctx, payerBankID, &details); err != nil {
		return nil, err
	}

	accounts := map[string]*BankSettlementAccount{
		payerBankID: payerAccount,
		payeeBankID: payeeAccount,
	}
	order := settlementOrder{payment: &payment, details: &details}

	if normalizedTier == PaymentTierUrgent && isFeasible([]settlementOrder{order}, accounts) {
		if err := settleCandidate(
			ctx,
			[]settlementOrder{order},
			accounts,
			"URGENT-"+paymentID,
			registeredAt,
		); err != nil {
			return nil, err
		}
		if err := saveAccount(ctx, payerAccount); err != nil {
			return nil, err
		}
		if err := saveAccount(ctx, payeeAccount); err != nil {
			return nil, err
		}
		if err := ctx.GetStub().SetEvent(eventPaymentSettled, []byte(paymentID)); err != nil {
			return nil, err
		}
		return &payment, nil
	}

	if details.ReservedAmount > 0 {
		if err := saveAccount(ctx, payerAccount); err != nil {
			return nil, err
		}
	}
	if err := savePayment(ctx, &payment); err != nil {
		return nil, err
	}
	if err := ctx.GetStub().PutState(queueIndexKey(&payment), []byte(paymentID)); err != nil {
		return nil, err
	}
	if err := ctx.GetStub().SetEvent(eventPaymentQueued, []byte(paymentID)); err != nil {
		return nil, err
	}
	return &payment, nil
}

func (c *PaymentContract) GetPayment(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) (*Payment, error) {
	payment, err := loadPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return nil, err
	}
	if mspID == centralBankMSPID {
		return payment, nil
	}
	payer, err := loadBank(ctx, payment.PayerBankID)
	if err != nil {
		return nil, err
	}
	payee, err := loadBank(ctx, payment.PayeeBankID)
	if err != nil {
		return nil, err
	}
	if mspID != payer.MSPID && mspID != payee.MSPID {
		return nil, fmt.Errorf("caller is not authorized for payment %s", paymentID)
	}
	return payment, nil
}

func (c *PaymentContract) GetPaymentDetails(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) (*PaymentPrivateDetails, error) {
	payment, err := loadPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if _, err := requireBankOrCentralBank(ctx, payment.PayerBankID); err != nil {
		return nil, err
	}
	return loadPaymentDetails(ctx, payment)
}

func (c *PaymentContract) GetPaymentReceipt(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) (*PaymentReceipt, error) {
	payment, err := loadPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if _, err := requireBankOrCentralBank(ctx, payment.PayeeBankID); err != nil {
		return nil, err
	}
	return loadPaymentReceipt(ctx, payment)
}

// CancelPayment is payer-only. Cancelling releases the order's reserve back
// to available balance and removes its queue index in the same transaction.
func (c *PaymentContract) CancelPayment(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) error {
	payment, err := loadPayment(ctx, paymentID)
	if err != nil {
		return err
	}
	payer, err := loadBank(ctx, payment.PayerBankID)
	if err != nil {
		return err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return err
	}
	if mspID != payer.MSPID {
		return fmt.Errorf("only the payer bank may cancel payment %s", paymentID)
	}
	if payment.Status != PaymentStatusQueued {
		return fmt.Errorf("only a queued payment can be cancelled")
	}

	details, err := loadPaymentDetails(ctx, payment)
	if err != nil {
		return err
	}
	if details.ReservedAmount > 0 {
		account, err := loadAccount(ctx, payment.PayerBankID)
		if err != nil {
			return err
		}
		if account.ReservedBalance < details.ReservedAmount {
			return fmt.Errorf("reserved balance for bank %s is inconsistent", payment.PayerBankID)
		}
		account.ReservedBalance -= details.ReservedAmount
		account.AvailableBalance += details.ReservedAmount
		if err := saveAccount(ctx, account); err != nil {
			return err
		}
	}
	if err := ctx.GetStub().DelState(queueIndexKey(payment)); err != nil {
		return err
	}
	payment.Status = PaymentStatusCancelled
	if err := savePayment(ctx, payment); err != nil {
		return err
	}
	return ctx.GetStub().SetEvent(eventPaymentCancelled, []byte(paymentID))
}
