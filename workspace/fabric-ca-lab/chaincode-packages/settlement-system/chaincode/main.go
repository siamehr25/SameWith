package main

import (
	"log"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

func main() {
	chaincode, err := contractapi.NewChaincode(
		&BankRegistryContract{},
		&AccountContract{},
		&PaymentContract{},
		&LiquidityContract{},
		&SettlementContract{},
	)
	if err != nil {
		log.Fatalf("failed to create settlement chaincode: %v", err)
	}

	if err := chaincode.Start(); err != nil {
		log.Fatalf("failed to start settlement chaincode: %v", err)
	}
}
