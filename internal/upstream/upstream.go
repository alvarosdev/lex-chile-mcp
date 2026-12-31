// Package upstream holds what the BCN and CGR clients share to call public
// services safely: a bounded cache, request coalescing, pacing and a circuit
// breaker that also counts timeouts.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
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
	if err != nil {
		t.count(req.Context(), err)
		return resp, err
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, counter: t, ctx: req.Context()}
	return resp, nil
}

// count records a failure of the service. A canceled request, or one that ran
// out of the time of the whole operation (which includes waiting for its
// turn), says nothing about the service.
func (t failureCounter) count(ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if operation, ok := ctx.Value(operationContext{}).(context.Context); ok && operation.Err() != nil {
		return
	}
	t.breaker.ApplyPolicies(&resty.Response{
		RawResponse: &http.Response{StatusCode: http.StatusGatewayTimeout},
	})
}

// countedBody counts an answer that stops halfway.
type countedBody struct {
	io.ReadCloser
	counter failureCounter
	ctx     context.Context
	failed  bool
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && !b.failed {
		b.failed = true
		b.counter.count(b.ctx, err)
	}
	return n, err
}

type operationContext struct{}

// WithLimit bounds a whole operation: waiting for its turn, attempts and
// backoff. The breaker does not count the attempts that this limit cuts.
func WithLimit(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	return context.WithValue(ctx, operationContext{}, ctx), cancel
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
	results := group.DoChan(operation, func() (value any, err error) {
		// This runs in its own goroutine: a panic here would end the server.
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in an upstream operation", "panic", r, "stack", string(debug.Stack()))
				err = fmt.Errorf("internal error: %v", r)
			}
		}()
		work, cancel := WithLimit(context.WithoutCancel(ctx), limit)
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
