package main

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// LiquidityContract lets a bank request liquidity. It never lets the bank
// create settlement money: approval either transfers its own reserve funds or
// raises a collateral-backed intraday credit limit.
type LiquidityContract struct {
	contractapi.Contract
}

// RequestLiquidity expects LiquidityRequest JSON in transient field
// "liquidityRequest"; amount therefore stays out of public arguments.
func (c *LiquidityContract) RequestLiquidity(
	ctx contractapi.TransactionContextInterface,
	requestID string,
	bankID string,
) error {
	if err := validateID("requestId", requestID); err != nil {
		return err
	}
	bank, err := requireActiveBank(ctx, bankID)
	if err != nil {
		return err
	}
	mspID, err := callerMSPID(ctx)
	if err != nil {
		return err
	}
	if mspID != bank.MSPID {
		return fmt.Errorf("a bank may request liquidity only for itself")
	}

	var request LiquidityRequest
	if err := transientJSON(ctx, "liquidityRequest", &request); err != nil {
		return err
	}
	if request.RequestID != requestID || request.BankID != bankID {
		return fmt.Errorf("transient liquidity request does not match its identifiers")
	}
	if request.Amount <= 0 || request.Amount > maxMonetaryValue {
		return fmt.Errorf("amount is out of range")
	}
	if err := validateTimestamp("createdAt", request.CreatedAt); err != nil {
		return err
	}
	if request.Type != LiquidityTransferFromReserve &&
		request.Type != LiquidityIntradayCredit {
		return fmt.Errorf("unsupported liquidity request type %s", request.Type)
	}

	existing, err := ctx.GetStub().GetPrivateData(
		liquidityCollection(bankID),
		liquidityRequestKey(requestID),
	)
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf("liquidity request %s already exists", requestID)
	}

	request.Status = LiquidityRequestPending
	request.DecidedAt = 0
	if err := saveLiquidityRequest(ctx, &request); err != nil {
		return err
	}
	return ctx.GetStub().SetEvent(eventLiquidityRequested, []byte(requestID))
}

func (c *LiquidityContract) GetLiquidityRequest(
	ctx contractapi.TransactionContextInterface,
	requestID string,
	bankID string,
) (*LiquidityRequest, error) {
	if _, err := requireBankOrCentralBank(ctx, bankID); err != nil {
		return nil, err
	}
	return loadLiquidityRequest(ctx, requestID, bankID)
}

func (c *LiquidityContract) ApproveLiquidityRequest(
	ctx contractapi.TransactionContextInterface,
	requestID string,
	bankID string,
	decidedAt int64,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	request, err := loadLiquidityRequest(ctx, requestID, bankID)
	if err != nil {
		return err
	}
	if request.Status != LiquidityRequestPending {
		return fmt.Errorf("liquidity request is not pending approval")
	}
	if err := validateTimestamp("decidedAt", decidedAt); err != nil {
		return err
	}
	if decidedAt < request.CreatedAt {
		return fmt.Errorf("decidedAt must not be before createdAt")
	}

	account, err := loadAccount(ctx, bankID)
	if err != nil {
		return err
	}
	switch request.Type {
	case LiquidityTransferFromReserve:
		if account.ReserveAccountBalance < request.Amount {
			return fmt.Errorf("reserve account balance is insufficient")
		}
		if account.AvailableBalance > maxMonetaryValue-request.Amount {
			return fmt.Errorf("available balance would exceed the supported maximum")
		}
		account.ReserveAccountBalance -= request.Amount
		account.AvailableBalance += request.Amount
	case LiquidityIntradayCredit:
		if account.IntradayCreditLimit+request.Amount > account.CollateralValue {
			return fmt.Errorf("requested credit exceeds collateral value")
		}
		account.IntradayCreditLimit += request.Amount
	default:
		return fmt.Errorf("unsupported liquidity request type %s", request.Type)
	}
	if err := validateAccount(account); err != nil {
		return err
	}
	if err := saveAccount(ctx, account); err != nil {
		return err
	}

	request.Status = LiquidityRequestApproved
	request.DecidedAt = decidedAt
	if err := saveLiquidityRequest(ctx, request); err != nil {
		return err
	}
	return ctx.GetStub().SetEvent(eventLiquidityDecided, []byte(requestID))
}

func (c *LiquidityContract) RejectLiquidityRequest(
	ctx contractapi.TransactionContextInterface,
	requestID string,
	bankID string,
	decidedAt int64,
) error {
	if err := requireCentralBank(ctx); err != nil {
		return err
	}
	request, err := loadLiquidityRequest(ctx, requestID, bankID)
	if err != nil {
		return err
	}
	if request.Status != LiquidityRequestPending {
		return fmt.Errorf("liquidity request is not pending approval")
	}
	if err := validateTimestamp("decidedAt", decidedAt); err != nil {
		return err
	}
	if decidedAt < request.CreatedAt {
		return fmt.Errorf("decidedAt must not be before createdAt")
	}
	request.Status = LiquidityRequestRejected
	request.DecidedAt = decidedAt
	if err := saveLiquidityRequest(ctx, request); err != nil {
		return err
	}
	return ctx.GetStub().SetEvent(eventLiquidityDecided, []byte(requestID))
}

func loadLiquidityRequest(
	ctx contractapi.TransactionContextInterface,
	requestID string,
	bankID string,
) (*LiquidityRequest, error) {
	data, err := ctx.GetStub().GetPrivateData(
		liquidityCollection(bankID),
		liquidityRequestKey(requestID),
	)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("liquidity request %s does not exist", requestID)
	}
	var request LiquidityRequest
	if err := json.Unmarshal(data, &request); err != nil {
		return nil, err
	}
	return &request, nil
}

func saveLiquidityRequest(
	ctx contractapi.TransactionContextInterface,
	request *LiquidityRequest,
) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return ctx.GetStub().PutPrivateData(
		liquidityCollection(request.BankID),
		liquidityRequestKey(request.RequestID),
		data,
	)
}
