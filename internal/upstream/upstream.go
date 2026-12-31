// Package upstream holds what the BCN and CGR clients share to call public
// services safely: a bounded cache, request coalescing, pacing and a circuit
// breaker that also counts timeouts.
package upstream

import (
	"context"
	"errors"
	"net/http"
	"time"

	"golang.org/x/sync/singleflight"
	"resty.dev/v3"

	"github.com/alvarosdev/lex-chile-mcp/internal/config"
)

// NewBreaker builds the circuit breaker of a resource.
func NewBreaker(cfg config.CircuitBreaker) *resty.CircuitBreakerCount {
	return resty.NewCircuitBreakerCount(
		uint64(cfg.FailureThreshold),
		uint64(cfg.SuccessThreshold),
		time.Duration(cfg.ResetTimeout),
	)
}

// CountFailures makes transport failures (timeouts, refused connections)
// count for the breaker. resty only counts the answers it receives, so a
// service that hangs would never open it.
func CountFailures(base http.RoundTripper, breaker resty.CircuitBreaker) http.RoundTripper {
	return failureCounter{base: base, breaker: breaker}
}

type failureCounter struct {
	base    http.RoundTripper
	breaker resty.CircuitBreaker
}

func (t failureCounter) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	// A canceled request says nothing about the service.
	if err != nil && !errors.Is(err, context.Canceled) {
		t.breaker.ApplyPolicies(&resty.Response{
			RawResponse: &http.Response{StatusCode: http.StatusGatewayTimeout},
		})
	}
	return resp, err
}

// NewPacer spaces the requests to one service: at most one per interval,
// retries included. It returns nil, which means no limit, without interval.
func NewPacer(interval time.Duration) resty.RateLimiter {
	if interval <= 0 {
		return nil
	}
	return resty.NewRateLimitTokenBucket(1/interval.Seconds(), 1)
}

// Share runs fn once for all the concurrent callers of an operation. The work
// does not depend on the caller that started it: each caller stops waiting
// when its own context ends, and limit bounds the work.
func Share[T any](ctx context.Context, group *singleflight.Group, operation string, limit time.Duration, fn func(context.Context) (T, error)) (T, error) {
	results := group.DoChan(operation, func() (any, error) {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		return fn(work)
	})
	var zero T
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case r := <-results:
		if r.Err != nil {
			return zero, r.Err
		}
		return r.Val.(T), nil
	}
}
