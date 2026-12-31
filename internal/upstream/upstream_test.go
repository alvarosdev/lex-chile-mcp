package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/singleflight"
	"resty.dev/v3"

	"github.com/alvarosdev/lex-chile-mcp/internal/config"
)

func TestCache_ExpiresAndEvictsTheLeastRecentlyUsed(t *testing.T) {
	now := time.Unix(0, 0)
	c := NewCache[int](2, time.Minute)
	c.now = func() time.Time { return now }
	c.Put("a", 1)
	c.Put("b", 2)
	_, ok := c.Get("a")
	require.True(t, ok)
	c.Put("c", 3) // evicts b: a was used later
	_, ok = c.Get("b")
	require.False(t, ok)

	now = now.Add(59 * time.Second)
	_, ok = c.Get("a")
	require.True(t, ok)
	c.Put("c", 4) // a new value restarts the clock
	now = now.Add(time.Second)
	_, ok = c.Get("a")
	require.False(t, ok, "reading does not extend the life of an entry")
	v, ok := c.Get("c")
	require.True(t, ok)
	require.Equal(t, 4, v)
}

func TestCache_WithoutTTLKeepsEntries(t *testing.T) {
	now := time.Unix(0, 0)
	c := NewCache[int](1, 0)
	c.now = func() time.Time { return now }
	c.Put("a", 1)
	now = now.Add(1000 * time.Hour)
	_, ok := c.Get("a")
	require.True(t, ok)
}

func TestShare_SurvivesTheCallerThatStartedIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group singleflight.Group
		var calls atomic.Int32
		work := func(ctx context.Context) (string, error) {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Second):
				return "ok", nil
			}
		}
		first, cancel := context.WithCancel(context.Background())
		firstErr := make(chan error, 1)
		go func() {
			_, err := Share(first, &group, "op", time.Minute, work)
			firstErr <- err
		}()
		synctest.Wait()
		second := make(chan string, 1)
		go func() {
			v, err := Share(context.Background(), &group, "op", time.Minute, work)
			second <- fmt.Sprint(v, err)
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-firstErr, context.Canceled)
		require.Equal(t, "ok<nil>", <-second)
		require.Equal(t, int32(1), calls.Load())
	})
}

func TestShare_LimitBoundsTheWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group singleflight.Group
		_, err := Share(context.Background(), &group, "op", time.Second, func(ctx context.Context) (int, error) {
			<-ctx.Done()
			return 0, ctx.Err()
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestTransport_TimeoutsOpenTheBreaker(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
		<-release
	}))
	defer server.Close()
	defer close(release)

	breaker := NewBreaker(config.CircuitBreaker{
		FailureThreshold: 2, SuccessThreshold: 1, ResetTimeout: config.Duration(time.Minute),
	})
	client := resty.New()
	client.SetTransport(NewTransport(client.Transport(), breaker, 50*time.Millisecond)).
		SetCircuitBreaker(breaker)

	// Requests canceled by the caller do not count.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for range 5 {
		_, err := client.R().SetContext(canceled).Get(server.URL)
		require.ErrorIs(t, err, context.Canceled)
	}
	for range 2 {
		_, err := client.R().Get(server.URL)
		require.Error(t, err)
		require.False(t, errors.Is(err, resty.ErrCircuitBreakerOpen))
	}
	_, err := client.R().Get(server.URL)
	require.ErrorIs(t, err, resty.ErrCircuitBreakerOpen)
	require.Equal(t, int32(2), calls.Load())
}

func TestPacer(t *testing.T) {
	require.Nil(t, NewPacer(0))
	synctest.Test(t, func(t *testing.T) {
		pacer := NewPacer(3 * time.Second)
		start := time.Now()
		for range 3 {
			require.NoError(t, pacer.Allow(context.Background()))
		}
		require.InDelta(t, 6, time.Since(start).Seconds(), 0.01)
	})
}

// testBreaker opens at the first failure.
func testBreaker() *resty.CircuitBreakerCount {
	return NewBreaker(config.CircuitBreaker{
		FailureThreshold: 1, SuccessThreshold: 1, ResetTimeout: config.Duration(time.Minute),
	})
}

func TestTransport_AnswerThatStopsHalfwayCounts(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("half"))
		_ = http.NewResponseController(w).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	breaker := testBreaker()
	client := http.Client{Transport: NewTransport(http.DefaultTransport, breaker, 50*time.Millisecond)}
	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, breaker.Allow())
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err)
	require.ErrorIs(t, breaker.Allow(), resty.ErrCircuitBreakerOpen)
}

func TestTransport_CompleteAnswerDoesNotCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	breaker := testBreaker()
	client := http.Client{Transport: NewTransport(http.DefaultTransport, breaker, time.Minute)}
	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, breaker.Allow())
}

func TestTransport_OperationLimitDoesNotCount(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	breaker := testBreaker()
	ctx, cancel := WithLimit(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	_, err = NewTransport(http.DefaultTransport, breaker, time.Minute).RoundTrip(req)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, breaker.Allow())
}

func TestShare_PanicIsAnError(t *testing.T) {
	var group singleflight.Group
	_, err := Share(context.Background(), &group, "op", time.Second, func(context.Context) (int, error) {
		panic("unexpected document")
	})
	require.ErrorContains(t, err, "unexpected document")
}

func TestTransport_WithoutTimeoutStillAnswers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer server.Close()
	client := http.Client{Transport: NewTransport(http.DefaultTransport, testBreaker(), 0)}
	resp, err := client.Get(server.URL)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
}
