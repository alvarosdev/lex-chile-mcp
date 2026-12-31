package upstream

import (
	"context"
	"errors"
	"fmt"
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

func TestCountFailures_TimeoutsOpenTheBreaker(t *testing.T) {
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
	client.SetTransport(CountFailures(client.Transport(), breaker)).
		SetCircuitBreaker(breaker).SetTimeout(50 * time.Millisecond)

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
