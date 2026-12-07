package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config contains all scheduler settings. Values are first read from
// SETTLEMENT_* environment variables and can then be overridden by flags.
type Config struct {
	PeerEndpoint    string
	TLSCACertFile   string
	TLSServerName   string
	TLSClientCert   string
	TLSClientKey    string
	Insecure        bool
	IdentityCert    string
	IdentityKey     string
	MSPID           string
	Channel         string
	ChaincodeName   string
	ContractName    string
	QueueLimit      int64
	MaxRemovals     int64
	MaxIterations   int64
	NearDeadline    int64
	DeadlineSafety  int64
	TickerInterval  time.Duration
	DebounceQuiet   time.Duration
	DebounceMaxWait time.Duration
	RequestTimeout  time.Duration
	CommitTimeout   time.Duration
	EventReconnect  time.Duration
	RetryAttempts   int
	RetryBackoff    time.Duration
	RetryMaxBackoff time.Duration
	RunOnStartup    bool
	CycleIDPrefix   string
}

func defaultConfig(lookupEnv func(string) (string, bool)) (Config, error) {
	cfg := Config{
		Channel:         "settlement-channel",
		ChaincodeName:   "settlement-cc",
		ContractName:    "SettlementContract",
		QueueLimit:      500,
		MaxRemovals:     500,
		MaxIterations:   10,
		NearDeadline:    60,
		DeadlineSafety:  5,
		TickerInterval:  5 * time.Second,
		DebounceQuiet:   500 * time.Millisecond,
		DebounceMaxWait: 2 * time.Second,
		RequestTimeout:  30 * time.Second,
		CommitTimeout:   60 * time.Second,
		EventReconnect:  2 * time.Second,
		RetryAttempts:   4,
		RetryBackoff:    250 * time.Millisecond,
		RetryMaxBackoff: 5 * time.Second,
		RunOnStartup:    true,
		CycleIDPrefix:   "cycle",
	}

	stringValues := []struct {
		env string
		dst *string
	}{
		{"SETTLEMENT_PEER_ENDPOINT", &cfg.PeerEndpoint},
		{"SETTLEMENT_TLS_CA_CERT", &cfg.TLSCACertFile},
		{"SETTLEMENT_TLS_SERVER_NAME", &cfg.TLSServerName},
		{"SETTLEMENT_TLS_CLIENT_CERT", &cfg.TLSClientCert},
		{"SETTLEMENT_TLS_CLIENT_KEY", &cfg.TLSClientKey},
		{"SETTLEMENT_IDENTITY_CERT", &cfg.IdentityCert},
		{"SETTLEMENT_IDENTITY_KEY", &cfg.IdentityKey},
		{"SETTLEMENT_MSP_ID", &cfg.MSPID},
		{"SETTLEMENT_CHANNEL", &cfg.Channel},
		{"SETTLEMENT_CHAINCODE", &cfg.ChaincodeName},
		{"SETTLEMENT_CONTRACT", &cfg.ContractName},
		{"SETTLEMENT_CYCLE_ID_PREFIX", &cfg.CycleIDPrefix},
	}
	for _, item := range stringValues {
		if value, ok := lookupEnv(item.env); ok {
			*item.dst = strings.TrimSpace(value)
		}
	}

	intValues := []struct {
		env string
		dst *int64
	}{
		{"SETTLEMENT_QUEUE_LIMIT", &cfg.QueueLimit},
		{"SETTLEMENT_MAX_REMOVALS", &cfg.MaxRemovals},
		{"SETTLEMENT_MAX_ITERATIONS", &cfg.MaxIterations},
		{"SETTLEMENT_NEAR_DEADLINE_WINDOW", &cfg.NearDeadline},
		{"SETTLEMENT_DEADLINE_SAFETY_MARGIN", &cfg.DeadlineSafety},
	}
	for _, item := range intValues {
		if value, ok := lookupEnv(item.env); ok {
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return Config{}, fmt.Errorf("parse %s: %w", item.env, err)
			}
			*item.dst = parsed
		}
	}
	if value, ok := lookupEnv("SETTLEMENT_RETRY_ATTEMPTS"); ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return Config{}, fmt.Errorf("parse SETTLEMENT_RETRY_ATTEMPTS: %w", err)
		}
		cfg.RetryAttempts = parsed
	}

	durationValues := []struct {
		env string
		dst *time.Duration
	}{
		{"SETTLEMENT_TICKER_INTERVAL", &cfg.TickerInterval},
		{"SETTLEMENT_DEBOUNCE_QUIET", &cfg.DebounceQuiet},
		{"SETTLEMENT_DEBOUNCE_MAX_WAIT", &cfg.DebounceMaxWait},
		{"SETTLEMENT_REQUEST_TIMEOUT", &cfg.RequestTimeout},
		{"SETTLEMENT_COMMIT_TIMEOUT", &cfg.CommitTimeout},
		{"SETTLEMENT_EVENT_RECONNECT_DELAY", &cfg.EventReconnect},
		{"SETTLEMENT_RETRY_BACKOFF", &cfg.RetryBackoff},
		{"SETTLEMENT_RETRY_MAX_BACKOFF", &cfg.RetryMaxBackoff},
	}
	for _, item := range durationValues {
		if value, ok := lookupEnv(item.env); ok {
			parsed, err := time.ParseDuration(strings.TrimSpace(value))
			if err != nil {
				return Config{}, fmt.Errorf("parse %s: %w", item.env, err)
			}
			*item.dst = parsed
		}
	}

	boolValues := []struct {
		env string
		dst *bool
	}{
		{"SETTLEMENT_INSECURE", &cfg.Insecure},
		{"SETTLEMENT_RUN_ON_STARTUP", &cfg.RunOnStartup},
	}
	for _, item := range boolValues {
		if value, ok := lookupEnv(item.env); ok {
			parsed, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return Config{}, fmt.Errorf("parse %s: %w", item.env, err)
			}
			*item.dst = parsed
		}
	}

	return cfg, nil
}

func loadConfig(args []string, lookupEnv func(string) (string, bool)) (Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	cfg, err := defaultConfig(lookupEnv)
	if err != nil {
		return Config{}, err
	}

	fs := flag.NewFlagSet("settlement-scheduler", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.PeerEndpoint, "peer-endpoint", cfg.PeerEndpoint, "central peer Gateway endpoint, host:port")
	fs.StringVar(&cfg.TLSCACertFile, "tls-ca-cert", cfg.TLSCACertFile, "PEM file containing the peer TLS CA certificate")
	fs.StringVar(&cfg.TLSServerName, "tls-server-name", cfg.TLSServerName, "optional TLS server-name override")
	fs.StringVar(&cfg.TLSClientCert, "tls-client-cert", cfg.TLSClientCert, "optional mTLS client certificate PEM file")
	fs.StringVar(&cfg.TLSClientKey, "tls-client-key", cfg.TLSClientKey, "optional mTLS client private-key PEM file")
	fs.BoolVar(&cfg.Insecure, "insecure", cfg.Insecure, "disable TLS (development only)")
	fs.StringVar(&cfg.IdentityCert, "identity-cert", cfg.IdentityCert, "central-bank identity certificate PEM file")
	fs.StringVar(&cfg.IdentityKey, "identity-key", cfg.IdentityKey, "central-bank identity private-key PEM file")
	fs.StringVar(&cfg.MSPID, "msp-id", cfg.MSPID, "central-bank MSP ID")
	fs.StringVar(&cfg.Channel, "channel", cfg.Channel, "Fabric channel name")
	fs.StringVar(&cfg.ChaincodeName, "chaincode", cfg.ChaincodeName, "chaincode name")
	fs.StringVar(&cfg.ContractName, "contract", cfg.ContractName, "named contract inside the chaincode")
	fs.Int64Var(&cfg.QueueLimit, "queue-limit", cfg.QueueLimit, "maximum queued payment IDs in one snapshot")
	fs.Int64Var(&cfg.MaxRemovals, "max-removals", cfg.MaxRemovals, "RunSettlementCycle maxRemovals parameter")
	fs.Int64Var(&cfg.MaxIterations, "max-iterations", cfg.MaxIterations, "RunSettlementCycle maxIterations parameter")
	fs.Int64Var(&cfg.NearDeadline, "near-deadline-window", cfg.NearDeadline, "RunSettlementCycle nearDeadlineWindow parameter (seconds)")
	fs.Int64Var(&cfg.DeadlineSafety, "deadline-safety-margin", cfg.DeadlineSafety, "RunSettlementCycle deadlineSafetyMargin parameter (seconds)")
	fs.DurationVar(&cfg.TickerInterval, "ticker-interval", cfg.TickerInterval, "periodic queue-check interval")
	fs.DurationVar(&cfg.DebounceQuiet, "debounce-quiet", cfg.DebounceQuiet, "quiet period after PaymentQueued events")
	fs.DurationVar(&cfg.DebounceMaxWait, "debounce-max-wait", cfg.DebounceMaxWait, "maximum delay while PaymentQueued events keep arriving")
	fs.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "evaluate/endorse/submit timeout")
	fs.DurationVar(&cfg.CommitTimeout, "commit-timeout", cfg.CommitTimeout, "commit-status timeout")
	fs.DurationVar(&cfg.EventReconnect, "event-reconnect-delay", cfg.EventReconnect, "delay before reconnecting the event stream")
	fs.IntVar(&cfg.RetryAttempts, "retry-attempts", cfg.RetryAttempts, "total submit attempts for retryable failures")
	fs.DurationVar(&cfg.RetryBackoff, "retry-backoff", cfg.RetryBackoff, "initial retry backoff")
	fs.DurationVar(&cfg.RetryMaxBackoff, "retry-max-backoff", cfg.RetryMaxBackoff, "maximum retry backoff")
	fs.BoolVar(&cfg.RunOnStartup, "run-on-startup", cfg.RunOnStartup, "check the queue immediately at startup")
	fs.StringVar(&cfg.CycleIDPrefix, "cycle-id-prefix", cfg.CycleIDPrefix, "prefix for generated cycle IDs")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) validate() error {
	required := []struct {
		name  string
		value string
	}{
		{"peer endpoint", cfg.PeerEndpoint},
		{"identity certificate", cfg.IdentityCert},
		{"identity key", cfg.IdentityKey},
		{"MSP ID", cfg.MSPID},
		{"channel", cfg.Channel},
		{"chaincode", cfg.ChaincodeName},
		{"contract", cfg.ContractName},
		{"cycle ID prefix", cfg.CycleIDPrefix},
	}
	for _, item := range required {
		if strings.TrimSpace(item.value) == "" {
			return fmt.Errorf("%s is required", item.name)
		}
	}
	if cfg.QueueLimit <= 0 || cfg.QueueLimit > 1000 {
		return fmt.Errorf("queue limit must be between 1 and 1000")
	}
	if cfg.MaxRemovals < 0 || cfg.MaxRemovals > 1000 {
		return fmt.Errorf("max removals must be between 0 and 1000")
	}
	if cfg.MaxIterations <= 0 || cfg.MaxIterations > 100 {
		return fmt.Errorf("max iterations must be between 1 and 100")
	}
	if cfg.NearDeadline < 0 || cfg.NearDeadline > 3600 {
		return fmt.Errorf("near-deadline window must be between 0 and 3600 seconds")
	}
	if cfg.DeadlineSafety < 0 || cfg.DeadlineSafety > 3600 {
		return fmt.Errorf("deadline safety margin must be between 0 and 3600 seconds")
	}
	if len(cfg.CycleIDPrefix) > 14 {
		return fmt.Errorf("cycle ID prefix must not exceed 14 characters")
	}
	for _, r := range cfg.CycleIDPrefix {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') &&
			(r < '0' || r > '9') && r != '-' && r != '_' {
			return fmt.Errorf("cycle ID prefix contains an unsupported character")
		}
	}
	if cfg.TickerInterval <= 0 {
		return fmt.Errorf("ticker interval must be positive")
	}
	if cfg.DebounceQuiet < 0 {
		return fmt.Errorf("debounce quiet period must not be negative")
	}
	if cfg.DebounceMaxWait <= 0 || cfg.DebounceMaxWait < cfg.DebounceQuiet {
		return fmt.Errorf("debounce max wait must be positive and at least the quiet period")
	}
	if cfg.RequestTimeout <= 0 || cfg.CommitTimeout <= 0 {
		return fmt.Errorf("request and commit timeouts must be positive")
	}
	if cfg.EventReconnect <= 0 {
		return fmt.Errorf("event reconnect delay must be positive")
	}
	if cfg.RetryAttempts <= 0 {
		return fmt.Errorf("retry attempts must be positive")
	}
	if cfg.RetryBackoff < 0 || cfg.RetryMaxBackoff < cfg.RetryBackoff {
		return fmt.Errorf("retry backoff values are invalid")
	}
	if (cfg.TLSClientCert == "") != (cfg.TLSClientKey == "") {
		return fmt.Errorf("TLS client certificate and key must be supplied together")
	}
	if cfg.Insecure {
		if cfg.TLSCACertFile != "" || cfg.TLSClientCert != "" || cfg.TLSClientKey != "" || cfg.TLSServerName != "" {
			return fmt.Errorf("TLS settings cannot be combined with insecure mode")
		}
	} else if cfg.TLSCACertFile == "" {
		return fmt.Errorf("TLS CA certificate is required unless insecure mode is explicitly enabled")
	}
	return nil
}
