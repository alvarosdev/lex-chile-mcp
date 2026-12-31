package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/alvarosdev/lex-chile-mcp/internal/server"
)

var quiet = slog.New(slog.DiscardHandler)

func startServer(t *testing.T, handler http.Handler, drain time.Duration) (url string, stop context.CancelFunc, done <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() { result <- serve(ctx, quiet, listener, handler, drain) }()
	return "http://" + listener.Addr().String(), cancel, result
}

func TestServe_ShutdownWaitsForRequestsInFlight(t *testing.T) {
	started, finished := make(chan struct{}), make(chan struct{})
	url, stop, done := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "complete")
		close(finished)
	}), 5*time.Second)
	body := make(chan string, 1)
	go func() {
		resp, err := http.Get(url)
		if err != nil {
			body <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()
	<-started
	stop()
	require.NoError(t, <-done)
	select {
	case <-finished:
	default:
		t.Fatal("serve returned with a request in flight")
	}
	require.Equal(t, "complete", <-body)
}

func TestServe_ShutdownClosesStreamsAfterTheDrain(t *testing.T) {
	started := make(chan struct{})
	url, stop, done := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).Flush()
		close(started)
		<-r.Context().Done()
	}), 100*time.Millisecond)
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	<-started
	stop()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("an open stream blocked the shutdown")
	}
}

const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

func post(t *testing.T, url string, headers map[string]string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(initialize))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestHandler_RoutesAuthAndOrigin(t *testing.T) {
	open := httptest.NewServer(newHandler(server.New(quiet), server.Config{}))
	defer open.Close()
	require.Equal(t, http.StatusOK, post(t, open.URL+"/mcp", nil))
	require.Equal(t, http.StatusForbidden, post(t, open.URL+"/mcp", map[string]string{"Origin": "https://evil.example"}))
	require.Equal(t, http.StatusNotFound, post(t, open.URL+"/other", nil))

	private := httptest.NewServer(newHandler(server.New(quiet), server.Config{AuthToken: "s3cret", Path: "/x"}))
	defer private.Close()
	require.Equal(t, http.StatusUnauthorized, post(t, private.URL+"/x", nil))
	require.Equal(t, http.StatusUnauthorized, post(t, private.URL+"/x", map[string]string{"Authorization": "Bearer no"}))
	require.Equal(t, http.StatusOK, post(t, private.URL+"/x", map[string]string{"Authorization": "Bearer s3cret"}))
	resp, err := http.Get(private.URL + "/health")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestHealthcheck(t *testing.T) {
	srv := httptest.NewServer(newHandler(server.New(quiet), server.Config{}))
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, healthcheck(server.Config{Transport: "http", Host: host, Port: port}))
	require.NoError(t, healthcheck(server.Config{Transport: "http", Host: "0.0.0.0", Port: port}))
	srv.Close()
	require.Error(t, healthcheck(server.Config{Transport: "http", Host: host, Port: port}))
	require.NoError(t, healthcheck(server.Config{Transport: "stdio"}))
}

func TestServe_SlowCallOutlivesTheBodyTimeout(t *testing.T) {
	canceled := make(chan error, 1)
	server := httptest.NewUnstartedServer(limitBodyTime(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		time.Sleep(300 * time.Millisecond) // a slow tool
		canceled <- r.Context().Err()
		_, _ = io.WriteString(w, "complete")
	}), 100*time.Millisecond))
	server.Start()
	defer server.Close()
	for _, body := range []io.Reader{strings.NewReader("x"), nil} {
		req, err := http.NewRequest(http.MethodPost, server.URL, body)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, "complete", string(b))
		require.NoError(t, <-canceled)
	}
}

func TestServe_SlowBodyIsCut(t *testing.T) {
	result := make(chan error, 1)
	server := httptest.NewServer(limitBodyTime(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		result <- err
	}), 50*time.Millisecond))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\npartial")
	require.NoError(t, err)
	select {
	case err := <-result:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("a client that never finishes its body holds the connection")
	}
}
