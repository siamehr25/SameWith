package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"strconv"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// gatewayLedgerClient adapts the Fabric Gateway Go SDK to ledgerClient.
type gatewayLedgerClient struct {
	gateway       *client.Gateway
	network       *client.Network
	contract      *client.Contract
	chaincodeName string
	connection    *grpc.ClientConn
}

func connectGateway(cfg Config) (*gatewayLedgerClient, error) {
	identityCertPEM, err := os.ReadFile(cfg.IdentityCert)
	if err != nil {
		return nil, fmt.Errorf("read identity certificate: %w", err)
	}
	certificate, err := identity.CertificateFromPEM(identityCertPEM)
	if err != nil {
		return nil, fmt.Errorf("parse identity certificate: %w", err)
	}
	id, err := identity.NewX509Identity(cfg.MSPID, certificate)
	if err != nil {
		return nil, fmt.Errorf("create X.509 identity: %w", err)
	}

	identityKeyPEM, err := os.ReadFile(cfg.IdentityKey)
	if err != nil {
		return nil, fmt.Errorf("read identity key: %w", err)
	}
	privateKey, err := identity.PrivateKeyFromPEM(identityKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse identity key: %w", err)
	}
	sign, err := identity.NewPrivateKeySign(privateKey)
	if err != nil {
		return nil, fmt.Errorf("create identity signer: %w", err)
	}

	transportCredentials, tlsClientCertHash, err := gatewayTransportCredentials(cfg)
	if err != nil {
		return nil, err
	}

	connection, err := grpc.Dial(
		cfg.PeerEndpoint,
		grpc.WithTransportCredentials(transportCredentials),
	)
	if err != nil {
		return nil, fmt.Errorf("create gRPC connection to peer %s: %w", cfg.PeerEndpoint, err)
	}

	options := []client.ConnectOption{
		client.WithSign(sign),
		client.WithClientConnection(connection),
		client.WithEvaluateTimeout(cfg.RequestTimeout),
		client.WithEndorseTimeout(cfg.RequestTimeout),
		client.WithSubmitTimeout(cfg.RequestTimeout),
		client.WithCommitStatusTimeout(cfg.CommitTimeout),
	}
	if len(tlsClientCertHash) > 0 {
		options = append(options, client.WithTLSClientCertificateHash(tlsClientCertHash))
	}

	gateway, err := client.Connect(id, options...)
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("connect Fabric Gateway client: %w", err)
	}

	network := gateway.GetNetwork(cfg.Channel)
	contract := network.GetContractWithName(cfg.ChaincodeName, cfg.ContractName)
	return &gatewayLedgerClient{
		gateway:       gateway,
		network:       network,
		contract:      contract,
		chaincodeName: cfg.ChaincodeName,
		connection:    connection,
	}, nil
}

func gatewayTransportCredentials(cfg Config) (credentials.TransportCredentials, []byte, error) {
	if cfg.Insecure {
		return insecure.NewCredentials(), nil, nil
	}

	caPEM, err := os.ReadFile(cfg.TLSCACertFile)
	if err != nil {
		return nil, nil, fmt.Errorf("read TLS CA certificate: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, nil, fmt.Errorf("TLS CA file %s does not contain a valid PEM certificate", cfg.TLSCACertFile)
	}

	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: cfg.TLSServerName,
	}

	var tlsClientCertHash []byte
	if cfg.TLSClientCert != "" {
		clientCert, err := tls.LoadX509KeyPair(cfg.TLSClientCert, cfg.TLSClientKey)
		if err != nil {
			return nil, nil, fmt.Errorf("load TLS client certificate/key: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{clientCert}

		clientCertPEM, err := os.ReadFile(cfg.TLSClientCert)
		if err != nil {
			return nil, nil, fmt.Errorf("read TLS client certificate: %w", err)
		}
		block, _ := pem.Decode(clientCertPEM)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, nil, fmt.Errorf("TLS client certificate %s is not a PEM certificate", cfg.TLSClientCert)
		}
		hash := sha256.Sum256(block.Bytes)
		tlsClientCertHash = hash[:]
	}

	return credentials.NewTLS(tlsConfig), tlsClientCertHash, nil
}

func (c *gatewayLedgerClient) QueuedPaymentIDs(ctx context.Context, limit int64) ([]string, error) {
	result, err := c.contract.EvaluateWithContext(
		ctx,
		"GetQueuedPaymentIDs",
		client.WithArguments(strconv.FormatInt(limit, 10)),
	)
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return []string{}, nil
	}
	var ids []string
	if err := json.Unmarshal(result, &ids); err != nil {
		return nil, fmt.Errorf("decode GetQueuedPaymentIDs result: %w", err)
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

func (c *gatewayLedgerClient) SubmitCycle(ctx context.Context, request CycleRequest) ([]byte, error) {
	return c.contract.SubmitWithContext(
		ctx,
		"RunSettlementCycle",
		client.WithArguments(request.Args()...),
	)
}

func (c *gatewayLedgerClient) PaymentQueuedEvents(ctx context.Context) (<-chan paymentEvent, error) {
	events, err := c.network.ChaincodeEvents(ctx, c.chaincodeName)
	if err != nil {
		return nil, err
	}

	filtered := make(chan paymentEvent, 128)
	go func() {
		defer close(filtered)
		for event := range events {
			if event == nil || event.EventName != "PaymentQueued" {
				continue
			}
			if event.ChaincodeName != "" && event.ChaincodeName != c.chaincodeName {
				continue
			}
			// Contract: payload contains only paymentID.
			filteredEvent := paymentEvent{
				PaymentID:     string(event.Payload),
				TransactionID: event.TransactionID,
				BlockNumber:   event.BlockNumber,
			}
			select {
			case <-ctx.Done():
				return
			case filtered <- filteredEvent:
			}
		}
	}()
	return filtered, nil
}

func (c *gatewayLedgerClient) Close() error {
	var firstErr error
	if c.gateway != nil {
		firstErr = c.gateway.Close()
	}
	if c.connection != nil {
		if err := c.connection.Close(); firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
