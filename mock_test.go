package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/v2/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// mockStub is an in-memory substitute for the Fabric ledger. It lets each
// stage be tested without starting peers, orderers or a Fabric network.
type mockStub struct {
	shim.ChaincodeStubInterface
	state     map[string][]byte
	private   map[string]map[string][]byte
	transient map[string][]byte
}

func newMockStub() *mockStub {
	return &mockStub{
		state:     map[string][]byte{},
		private:   map[string]map[string][]byte{},
		transient: map[string][]byte{},
	}
}

func (s *mockStub) GetState(key string) ([]byte, error) {
	value, ok := s.state[key]
	if !ok {
		return nil, nil
	}
	return append([]byte(nil), value...), nil
}

func (s *mockStub) PutState(key string, value []byte) error {
	s.state[key] = append([]byte(nil), value...)
	return nil
}

func (s *mockStub) DelState(key string) error {
	delete(s.state, key)
	return nil
}

func (s *mockStub) GetPrivateData(collection string, key string) ([]byte, error) {
	collectionState, ok := s.private[collection]
	if !ok {
		return nil, nil
	}
	value, ok := collectionState[key]
	if !ok {
		return nil, nil
	}
	return append([]byte(nil), value...), nil
}

func (s *mockStub) PutPrivateData(collection string, key string, value []byte) error {
	if _, ok := s.private[collection]; !ok {
		s.private[collection] = map[string][]byte{}
	}
	s.private[collection][key] = append([]byte(nil), value...)
	return nil
}

func (s *mockStub) GetTransient() (map[string][]byte, error) {
	return s.transient, nil
}

type mockClientIdentity struct {
	cid.ClientIdentity
	mspID string
}

func (i *mockClientIdentity) GetMSPID() (string, error) {
	return i.mspID, nil
}

type mockTransactionContext struct {
	contractapi.TransactionContextInterface
	stub     *mockStub
	identity *mockClientIdentity
}

func (c *mockTransactionContext) GetStub() shim.ChaincodeStubInterface {
	return c.stub
}

func (c *mockTransactionContext) GetClientIdentity() cid.ClientIdentity {
	return c.identity
}

func newMockContext(stub *mockStub, mspID string) *mockTransactionContext {
	return &mockTransactionContext{
		stub:     stub,
		identity: &mockClientIdentity{mspID: mspID},
	}
}

func seedBank(t *testing.T, stub *mockStub, bank BankProfile) {
	t.Helper()
	data, err := json.Marshal(bank)
	if err != nil {
		t.Fatal(err)
	}
	if err := stub.PutState(bankKey(bank.BankID), data); err != nil {
		t.Fatal(err)
	}
}

func seedAccount(t *testing.T, stub *mockStub, account BankSettlementAccount) {
	t.Helper()
	data, err := json.Marshal(account)
	if err != nil {
		t.Fatal(err)
	}
	if err := stub.PutPrivateData(
		accountCollection(account.BankID),
		accountKey(account.BankID),
		data,
	); err != nil {
		t.Fatal(err)
	}
}

func readJSONFile(t *testing.T, path string, target interface{}) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}
