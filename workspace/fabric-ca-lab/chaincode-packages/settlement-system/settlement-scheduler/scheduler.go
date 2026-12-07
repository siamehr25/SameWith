package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// CycleRequest is the complete business request sent to RunSettlementCycle.
// Retries reuse this value unchanged, including cycleID and cycleTime.
type CycleRequest struct {
	CycleID              string
	CycleTime            int64
	MaxRemovals          int64
	MaxIterations        int64
	NearDeadlineWindow   int64
	DeadlineSafetyMargin int64
	SnapshotIDs          []string
	SnapshotIDsJSON      string
}

// Args returns arguments in the exact chaincode API order:
// RunSettlementCycle(cycleID, cycleTime, maxRemovals, maxIterations,
// nearDeadlineWindow, deadlineSafetyMargin, snapshotIDsJSON).
func (r CycleRequest) Args() []string {
	return []string{
		r.CycleID,
		strconv.FormatInt(r.CycleTime, 10),
		strconv.FormatInt(r.MaxRemovals, 10),
		strconv.FormatInt(r.MaxIterations, 10),
		strconv.FormatInt(r.NearDeadlineWindow, 10),
		strconv.FormatInt(r.DeadlineSafetyMargin, 10),
		r.SnapshotIDsJSON,
	}
}

type paymentEvent struct {
	PaymentID     string
	TransactionID string
	BlockNumber   uint64
}

// ledgerClient is the small surface the scheduler needs from Fabric. Keeping
// it as an interface lets debounce/retry/cycle logic be tested without a peer.
type ledgerClient interface {
	QueuedPaymentIDs(ctx context.Context, limit int64) ([]string, error)
	SubmitCycle(ctx context.Context, request CycleRequest) ([]byte, error)
	PaymentQueuedEvents(ctx context.Context) (<-chan paymentEvent, error)
}

type scheduler struct {
	cfg        Config
	client     ledgerClient
	logger     *slog.Logger
	now        func() time.Time
	newCycleID func(time.Time) (string, error)
	sleep      func(context.Context, time.Duration) error
	triggers   chan string
}

func newScheduler(cfg Config, client ledgerClient, logger *slog.Logger) *scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	s := &scheduler{
		cfg:      cfg,
		client:   client,
		logger:   logger,
		now:      time.Now,
		sleep:    sleepContext,
		triggers: make(chan string, 1),
	}
	s.newCycleID = s.generateCycleID
	return s
}

func (s *scheduler) run(ctx context.Context) error {
	eventSignals := make(chan struct{}, 128)
	debounce := newDebouncer(s.cfg.DebounceQuiet, s.cfg.DebounceMaxWait)
	go debounce.run(ctx, eventSignals, func() {
		s.requestTrigger("event")
	})
	go s.eventLoop(ctx, eventSignals)

	if s.cfg.RunOnStartup {
		s.requestTrigger("startup")
	}

	ticker := time.NewTicker(s.cfg.TickerInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.requestTrigger("ticker")
		case reason := <-s.triggers:
			if err := s.runCycleOnce(ctx, reason); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				s.logger.Error("settlement cycle failed", "reason", reason, "error", err)
			}
		}
	}
}

// requestTrigger coalesces triggers. At most one additional cycle is queued
// while a cycle is running; the next cycle re-queries the queue anyway.
func (s *scheduler) requestTrigger(reason string) {
	select {
	case s.triggers <- reason:
	default:
		s.logger.Debug("settlement trigger coalesced", "reason", reason)
	}
}

func (s *scheduler) eventLoop(ctx context.Context, signals chan<- struct{}) {
	for {
		events, err := s.client.PaymentQueuedEvents(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.logger.Error("subscribe to PaymentQueued events failed", "error", err)
		} else {
			s.consumeEvents(ctx, events, signals)
			if ctx.Err() != nil {
				return
			}
			s.logger.Warn("PaymentQueued event stream closed; reconnecting")
		}

		if err := s.sleep(ctx, s.cfg.EventReconnect); err != nil {
			return
		}
	}
}

func (s *scheduler) consumeEvents(ctx context.Context, events <-chan paymentEvent, signals chan<- struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			s.logger.Debug("PaymentQueued event received",
				"paymentID", event.PaymentID,
				"transactionID", event.TransactionID,
				"blockNumber", event.BlockNumber,
			)
			// The payload is only a wake-up hint. The authoritative snapshot
			// always comes from GetQueuedPaymentIDs, so dropping/coalescing
			// excess signals is safe; the ticker is a further fallback.
			select {
			case signals <- struct{}{}:
			default:
			}
		}
	}
}

func (s *scheduler) runCycleOnce(ctx context.Context, reason string) error {
	queryCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	ids, err := s.client.QueuedPaymentIDs(queryCtx, s.cfg.QueueLimit)
	cancel()
	if err != nil {
		return fmt.Errorf("query queued payments: %w", err)
	}

	snapshot := normalizeSnapshot(ids, s.cfg.QueueLimit)
	if len(snapshot) == 0 {
		s.logger.Debug("settlement queue is empty", "reason", reason)
		return nil
	}

	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}
	now := s.now().UTC()
	cycleID, err := s.newCycleID(now)
	if err != nil {
		return fmt.Errorf("generate cycle ID: %w", err)
	}
	request := CycleRequest{
		CycleID:              cycleID,
		CycleTime:            now.Unix(),
		MaxRemovals:          s.cfg.MaxRemovals,
		MaxIterations:        s.cfg.MaxIterations,
		NearDeadlineWindow:   s.cfg.NearDeadline,
		DeadlineSafetyMargin: s.cfg.DeadlineSafety,
		SnapshotIDs:          snapshot,
		SnapshotIDsJSON:      string(snapshotJSON),
	}

	s.logger.Info("submitting settlement cycle",
		"reason", reason,
		"cycleID", request.CycleID,
		"cycleTime", request.CycleTime,
		"snapshotSize", len(snapshot),
	)

	policy := retryPolicy{
		attempts:   s.cfg.RetryAttempts,
		backoff:    s.cfg.RetryBackoff,
		maxBackoff: s.cfg.RetryMaxBackoff,
		sleep:      s.sleep,
		onRetry: func(attempt int, err error, delay time.Duration) {
			s.logger.Warn("retrying settlement cycle with identical request",
				"cycleID", request.CycleID,
				"attempt", attempt,
				"nextAttempt", attempt+1,
				"delay", delay.String(),
				"error", err,
			)
		},
	}
	result, err := submitWithRetry(ctx, policy, func(attemptCtx context.Context) ([]byte, error) {
		// A fresh Fabric proposal/transaction is created by the SDK for each
		// attempt, but every business argument is identical.
		submitCtx, cancel := context.WithTimeout(attemptCtx, s.cfg.RequestTimeout+s.cfg.CommitTimeout)
		defer cancel()
		return s.client.SubmitCycle(submitCtx, request)
	})
	if err != nil {
		return fmt.Errorf("submit settlement cycle %s: %w", request.CycleID, err)
	}

	s.logger.Info("settlement cycle committed",
		"cycleID", request.CycleID,
		"snapshotSize", len(snapshot),
		"result", strings.TrimSpace(string(result)),
	)
	return nil
}

func normalizeSnapshot(ids []string, limit int64) []string {
	if limit <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	snapshot := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		snapshot = append(snapshot, id)
		if int64(len(snapshot)) >= limit {
			break
		}
	}
	return snapshot
}

var cycleSequence atomic.Uint64

func (s *scheduler) generateCycleID(now time.Time) (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	sequence := cycleSequence.Add(1)
	return fmt.Sprintf("%s-%s-%06d-%s",
		s.cfg.CycleIDPrefix,
		now.UTC().Format("20060102T150405000000000Z"),
		sequence,
		hex.EncodeToString(random),
	), nil
}
