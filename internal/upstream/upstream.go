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

// NewTransport adds two things that resty does not do:
//
//   - It bounds each attempt by timeout (see WithAttemptTimeout). resty drops
//     its own timeout when the context has a deadline, as every operation
//     here does, so one hung attempt would use the time of all the retries.
//   - It makes transport failures (timeouts, refused connections) count for
//     the breaker. resty only counts the answers it receives, so a service
//     that hangs would never open it.
func NewTransport(base http.RoundTripper, breaker resty.CircuitBreaker, timeout time.Duration) http.RoundTripper {
	return transport{base: base, breaker: breaker, timeout: timeout}
}

type transport struct {
	base    http.RoundTripper
	breaker resty.CircuitBreaker
	timeout time.Duration
}

// maxAttempt bounds the attempts of a resource without timeout.
const maxAttempt = time.Minute

type attemptTimeout struct{}

// WithAttemptTimeout replaces the attempt timeout of the transport for the
// requests of ctx.
func WithAttemptTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, attemptTimeout{}, timeout)
}

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	timeout := t.timeout
	if v, ok := req.Context().Value(attemptTimeout{}).(time.Duration); ok {
		timeout = v
	}
	if timeout <= 0 { // no own limit: the operation bounds the attempt
		timeout = maxAttempt
	}
	attempt, cancel := context.WithTimeout(req.Context(), timeout)
	resp, err := t.base.RoundTrip(req.WithContext(attempt))
	if err != nil {
		cancel()
		t.count(req.Context(), err)
		return resp, err
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, transport: t, ctx: req.Context(), cancel: cancel}
	return resp, nil
}

// count records a failure of the service. A canceled request, or one that ran
// out of the time of the whole operation (which includes waiting for its
// turn), says nothing about the service.
func (t transport) count(ctx context.Context, err error) {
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

// countedBody counts an answer that stops halfway, and ends the attempt when
// the body is closed.
type countedBody struct {
	io.ReadCloser
	transport transport
	ctx       context.Context
	cancel    context.CancelFunc
	failed    bool
}

func (b *countedBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && !b.failed {
		b.failed = true
		b.transport.count(b.ctx, err)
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
