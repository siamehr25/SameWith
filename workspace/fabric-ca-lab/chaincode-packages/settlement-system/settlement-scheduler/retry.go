package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// isRetryableSubmitError identifies failures for which resubmitting exactly
// the same business request is meaningful:
//
//   - MVCC/phantom validation conflicts: the transaction was not applied.
//   - submit/commit-status failures: the final outcome may be unknown, so
//     safety depends on chaincode treating cycleID idempotently.
//   - selected transient endorsement/gRPC failures.
//
// Deterministic endorsement failures (for example authorization or invalid
// arguments) are not retried.
func isRetryableSubmitError(err error) bool {
	if err == nil {
		return false
	}

	// Check concrete SDK error types first. This also avoids depending on
	// their Unwrap implementations for the common unwrapped case.
	switch typedErr := err.(type) {
	case *client.CommitError:
		return typedErr.Code == peer.TxValidationCode_MVCC_READ_CONFLICT ||
			typedErr.Code == peer.TxValidationCode_PHANTOM_READ_CONFLICT
	case *client.CommitStatusError, *client.SubmitError:
		return true
	case *client.EndorseError:
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
			return true
		default:
			return false
		}
	}

	var commitErr *client.CommitError
	if errors.As(err, &commitErr) {
		return commitErr.Code == peer.TxValidationCode_MVCC_READ_CONFLICT ||
			commitErr.Code == peer.TxValidationCode_PHANTOM_READ_CONFLICT
	}

	var commitStatusErr *client.CommitStatusError
	if errors.As(err, &commitStatusErr) {
		return true
	}

	var submitErr *client.SubmitError
	if errors.As(err, &submitErr) {
		return true
	}

	var endorseErr *client.EndorseError
	if errors.As(err, &endorseErr) {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
			return true
		default:
			return false
		}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted:
		return true
	default:
		return false
	}
}

type retryPolicy struct {
	attempts   int
	backoff    time.Duration
	maxBackoff time.Duration
	sleep      func(context.Context, time.Duration) error
	onRetry    func(attempt int, err error, delay time.Duration)
}

func submitWithRetry(
	ctx context.Context,
	policy retryPolicy,
	submit func(context.Context) ([]byte, error),
) ([]byte, error) {
	if policy.attempts <= 0 {
		return nil, fmt.Errorf("retry attempts must be positive")
	}
	if policy.sleep == nil {
		policy.sleep = sleepContext
	}

	delay := policy.backoff
	var lastErr error
	for attempt := 1; attempt <= policy.attempts; attempt++ {
		result, err := submit(ctx)
		if err == nil {
			return result, nil
		}
		lastErr = err

		if attempt == policy.attempts || !isRetryableSubmitError(err) {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if policy.onRetry != nil {
			policy.onRetry(attempt, err, delay)
		}
		if err := policy.sleep(ctx, delay); err != nil {
			return nil, err
		}
		delay = nextBackoff(delay, policy.maxBackoff)
	}
	return nil, lastErr
}

func nextBackoff(current, maximum time.Duration) time.Duration {
	if current <= 0 {
		return current
	}
	next := current * 2
	if next < current || next > maximum {
		return maximum
	}
	return next
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
