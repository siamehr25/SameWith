package main

import (
	"strings"
	"testing"
	"time"
)

func envFrom(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func TestLoadConfigEnvAndFlagOverride(t *testing.T) {
	env := envFrom(map[string]string{
		"SETTLEMENT_PEER_ENDPOINT":          "peer.example.org:7051",
		"SETTLEMENT_TLS_CA_CERT":            "/tmp/ca.pem",
		"SETTLEMENT_IDENTITY_CERT":          "/tmp/cert.pem",
		"SETTLEMENT_IDENTITY_KEY":           "/tmp/key.pem",
		"SETTLEMENT_MSP_ID":                 "CentralBankMSP",
		"SETTLEMENT_CHANNEL":                "env-channel",
		"SETTLEMENT_QUEUE_LIMIT":            "123",
		"SETTLEMENT_NEAR_DEADLINE_WINDOW":   "90",
		"SETTLEMENT_DEADLINE_SAFETY_MARGIN": "7",
		"SETTLEMENT_TICKER_INTERVAL":        "3s",
		"SETTLEMENT_RUN_ON_STARTUP":         "false",
	})

	cfg, err := loadConfig([]string{
		"--channel=flag-channel",
		"--near-deadline-window=45",
		"--queue-limit=25",
	}, env)
	if err != nil {
		t.Fatalf("loadConfig returned error: %v", err)
	}
	if cfg.Channel != "flag-channel" {
		t.Fatalf("channel = %q, want flag override", cfg.Channel)
	}
	if cfg.ChaincodeName != "settlement-cc" || cfg.ContractName != "SettlementContract" {
		t.Fatalf("unexpected defaults: chaincode=%q contract=%q", cfg.ChaincodeName, cfg.ContractName)
	}
	if cfg.QueueLimit != 25 || cfg.NearDeadline != 45 || cfg.DeadlineSafety != 7 {
		t.Fatalf("unexpected numeric config: %+v", cfg)
	}
	if cfg.TickerInterval != 3*time.Second || cfg.RunOnStartup {
		t.Fatalf("unexpected duration/bool config: ticker=%s startup=%v", cfg.TickerInterval, cfg.RunOnStartup)
	}
}

func TestLoadConfigRejectsMissingTLSAndBadEnv(t *testing.T) {
	base := map[string]string{
		"SETTLEMENT_PEER_ENDPOINT": "peer.example.org:7051",
		"SETTLEMENT_IDENTITY_CERT": "/tmp/cert.pem",
		"SETTLEMENT_IDENTITY_KEY":  "/tmp/key.pem",
		"SETTLEMENT_MSP_ID":        "CentralBankMSP",
	}
	if _, err := loadConfig(nil, envFrom(base)); err == nil || !strings.Contains(err.Error(), "TLS CA") {
		t.Fatalf("expected TLS CA error, got %v", err)
	}

	base["SETTLEMENT_TLS_CA_CERT"] = "/tmp/ca.pem"
	base["SETTLEMENT_NEAR_DEADLINE_WINDOW"] = "not-a-number"
	if _, err := loadConfig(nil, envFrom(base)); err == nil || !strings.Contains(err.Error(), "SETTLEMENT_NEAR_DEADLINE_WINDOW") {
		t.Fatalf("expected env parse error, got %v", err)
	}
}

func TestCycleRequestArgsOrder(t *testing.T) {
	request := CycleRequest{
		CycleID:              "cycle-1",
		CycleTime:            1700000000,
		MaxRemovals:          11,
		MaxIterations:        12,
		NearDeadlineWindow:   13,
		DeadlineSafetyMargin: 14,
		SnapshotIDsJSON:      `["P1","P2"]`,
	}
	got := strings.Join(request.Args(), "|")
	want := `cycle-1|1700000000|11|12|13|14|["P1","P2"]`
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}
