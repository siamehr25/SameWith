package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeLedgerClient struct {
	ids      []string
	requests []CycleRequest
	errors   []error
}

func (f *fakeLedgerClient) QueuedPaymentIDs(context.Context, int64) ([]string, error) {
	return append([]string(nil), f.ids...), nil
}

func (f *fakeLedgerClient) SubmitCycle(_ context.Context, request CycleRequest) ([]byte, error) {
	f.requests = append(f.requests, request)
	if len(f.errors) == 0 {
		return []byte(`{"ok":true}`), nil
	}
	err := f.errors[0]
	f.errors = f.errors[1:]
	if err != nil {
		return nil, err
	}
	return []byte(`{"ok":true}`), nil
}

func (f *fakeLedgerClient) PaymentQueuedEvents(context.Context) (<-chan paymentEvent, error) {
	ch := make(chan paymentEvent)
	close(ch)
	return ch, nil
}

func testSchedulerConfig() Config {
	return Config{
		QueueLimit:      3,
		MaxRemovals:     11,
		MaxIterations:   12,
		NearDeadline:    13,
		DeadlineSafety:  14,
		RequestTimeout:  time.Second,
		CommitTimeout:   time.Second,
		RetryAttempts:   4,
		RetryBackoff:    10 * time.Millisecond,
		RetryMaxBackoff: 25 * time.Millisecond,
		CycleIDPrefix:   "test",
	}
}

func TestRunCycleOnceRetriesIdenticalRequestAfterMVCC(t *testing.T) {
	fake := &fakeLedgerClient{
		ids: []string{"P1", "P2", "P1", "", "P3", "P4"},
		errors: []error{
			&client.CommitError{
				TransactionID: "tx-1",
				Code:          peer.TxValidationCode_MVCC_READ_CONFLICT,
			},
			nil,
		},
	}
	scheduler := newScheduler(testSchedulerConfig(), fake, slog.New(slog.NewTextHandler(io.Discard, nil)))
	scheduler.now = func() time.Time { return time.Unix(1700000000, 0) }
	scheduler.newCycleID = func(time.Time) (string, error) { return "cycle-fixed", nil }
	var delays []time.Duration
	scheduler.sleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}

	if err := scheduler.runCycleOnce(context.Background(), "test"); err != nil {
		t.Fatalf("runCycleOnce returned error: %v", err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("submit attempts = %d, want 2", len(fake.requests))
	}
	if !reflect.DeepEqual(fake.requests[0], fake.requests[1]) {
		t.Fatalf("retry request changed:\nfirst:  %+v\nsecond: %+v", fake.requests[0], fake.requests[1])
	}
	request := fake.requests[0]
	if request.CycleID != "cycle-fixed" || request.CycleTime != 1700000000 {
		t.Fatalf("unexpected cycle identity/time: %+v", request)
	}
	if request.MaxRemovals != 11 || request.MaxIterations != 12 || request.NearDeadlineWindow != 13 || request.DeadlineSafetyMargin != 14 {
		t.Fatalf("unexpected cycle parameters: %+v", request)
	}
	if request.SnapshotIDsJSON != `["P1","P2","P3"]` {
		t.Fatalf("snapshot JSON = %s", request.SnapshotIDsJSON)
	}
	if len(delays) != 1 || delays[0] != 10*time.Millisecond {
		t.Fatalf("retry delays = %v", delays)
	}
}

func TestRunCycleOnceEmptyQueueDoesNotSubmit(t *testing.T) {
	fake := &fakeLedgerClient{}
	scheduler := newScheduler(testSchedulerConfig(), fake, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := scheduler.runCycleOnce(context.Background(), "test"); err != nil {
		t.Fatalf("runCycleOnce returned error: %v", err)
	}
	if len(fake.requests) != 0 {
		t.Fatalf("empty queue submitted %d cycles", len(fake.requests))
	}
}

func TestRetryClassificationAndLimit(t *testing.T) {
	unknown := &client.CommitStatusError{
		TransactionError: &client.TransactionError{TransactionID: "tx-unknown"},
	}
	if !isRetryableSubmitError(unknown) {
		t.Fatal("commit-status failure should be retryable as unknown outcome")
	}
	phantom := &client.CommitError{Code: peer.TxValidationCode_PHANTOM_READ_CONFLICT}
	if !isRetryableSubmitError(phantom) {
		t.Fatal("phantom conflict should be retryable")
	}
	deterministic := status.Error(codes.InvalidArgument, "invalid cycle arguments")
	if isRetryableSubmitError(deterministic) {
		t.Fatal("deterministic invalid-argument failure should not be retryable")
	}
	if !isRetryableSubmitError(status.Error(codes.Unavailable, "peer unavailable")) {
		t.Fatal("gRPC unavailable should be retryable")
	}
	if isRetryableSubmitError(errors.New("invalid argument")) {
		t.Fatal("plain deterministic error should not be retryable")
	}

	attempts := 0
	_, err := submitWithRetry(context.Background(), retryPolicy{
		attempts:   3,
		backoff:    time.Millisecond,
		maxBackoff: 2 * time.Millisecond,
		sleep: func(context.Context, time.Duration) error {
			return nil
		},
	}, func(context.Context) ([]byte, error) {
		attempts++
		return nil, unknown
	})
	if !errors.Is(err, unknown) {
		t.Fatalf("error = %v, want unknown commit-status error", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestNormalizeSnapshot(t *testing.T) {
	got := normalizeSnapshot([]string{" P2 ", "P1", "P2", "", "P3"}, 2)
	want := []string{"P2", "P1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeSnapshot = %v, want %v", got, want)
	}
}

func TestGenerateCycleIDFormatAndUniqueness(t *testing.T) {
	scheduler := newScheduler(testSchedulerConfig(), &fakeLedgerClient{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Unix(1700000000, 123456789)
	first, err := scheduler.generateCycleID(now)
	if err != nil {
		t.Fatalf("generateCycleID returned error: %v", err)
	}
	second, err := scheduler.generateCycleID(now)
	if err != nil {
		t.Fatalf("generateCycleID returned error: %v", err)
	}
	if first == second {
		t.Fatalf("cycle IDs are not unique: %s", first)
	}
	if len(first) > 64 || !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(first) {
		t.Fatalf("cycle ID %q does not satisfy chaincode ID constraints", first)
	}
}
