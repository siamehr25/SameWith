package main

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// PaymentContract registers public payment metadata and private payment
// details. Amount and IBANs arrive through transient field "paymentDetails".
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
) error {
	if err := validateID("paymentId", paymentID); err != nil {
		return err
	}
	if payerBankID == payeeBankID {
		return fmt.Errorf("payer and payee banks must differ")
	}
	payer, err := requireActiveBank(ctx, payerBankID)
	if err != nil {
		return err
	}
	if _, err := requireActiveBank(ctx, payeeBankID); err != nil {
		return err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return err
	}
	if mspID != payer.MSPID {
		return fmt.Errorf("a bank may submit payments only for itself")
	}

	normalizedTier, err := normalizeTier(tier)
	if err != nil {
		return err
	}
	if registeredAt < 0 || deadline < registeredAt || sequence < 0 {
		return fmt.Errorf("invalid registeredAt, deadline or sequence")
	}

	existing, err := ctx.GetStub().GetState(paymentKey(paymentID))
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf("payment %s already exists", paymentID)
	}

	var details PaymentPrivateDetails
	if err := transientJSON(ctx, "paymentDetails", &details); err != nil {
		return err
	}
	if details.PaymentID != paymentID {
		return fmt.Errorf("transient paymentId does not match %s", paymentID)
	}
	if details.Amount <= 0 || details.DebtorIBAN == "" || details.CreditorIBAN == "" {
		return fmt.Errorf("amount, debtorIban and creditorIban are required")
	}
	if details.ReservedAmount < 0 || details.ReservedAmount > details.Amount {
		return fmt.Errorf("reservedAmount must be between zero and amount")
	}
	if details.ReservedAmount > 0 {
		account, err := loadAccount(ctx, payerBankID)
		if err != nil {
			return err
		}
		if account.AvailableBalance < details.ReservedAmount {
			return fmt.Errorf("available balance is insufficient for the requested reserve")
		}
		account.AvailableBalance -= details.ReservedAmount
		account.ReservedBalance += details.ReservedAmount
		if err := validateAccount(account); err != nil {
			return err
		}
		if err := saveAccount(ctx, account); err != nil {
			return err
		}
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
	if err := savePayment(ctx, &payment); err != nil {
		return err
	}
	if err := ctx.GetStub().PutState(queueIndexKey(&payment), []byte(paymentID)); err != nil {
		return err
	}

	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutPrivateData(
		paymentCollection(payerBankID),
		paymentDetailsKey(paymentID),
		detailsJSON,
	)
}

func (c *PaymentContract) GetPayment(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) (*Payment, error) {
	return loadPayment(ctx, paymentID)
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

func (c *PaymentContract) CancelPayment(
	ctx contractapi.TransactionContextInterface,
	paymentID string,
) error {
	payment, err := loadPayment(ctx, paymentID)
	if err != nil {
		return err
	}
	if _, err := requireBankOrCentralBank(ctx, payment.PayerBankID); err != nil {
		return err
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
		if err := validateAccount(account); err != nil {
			return err
		}
		if err := saveAccount(ctx, account); err != nil {
			return err
		}
	}
	if err := ctx.GetStub().DelState(queueIndexKey(payment)); err != nil {
		return err
	}
	payment.Status = PaymentStatusCancelled
	return savePayment(ctx, payment)
}
