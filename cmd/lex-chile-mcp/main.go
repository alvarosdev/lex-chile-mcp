// Lex Chile MCP Server.
//
// Supports stdio and streamable HTTP transports with optional
// bearer-token authentication.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alvarosdev/lex-chile-mcp/internal/bcn"
	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
	"github.com/alvarosdev/lex-chile-mcp/internal/config"
	bcnPrompts "github.com/alvarosdev/lex-chile-mcp/internal/prompts/bcn"
	cgrPrompts "github.com/alvarosdev/lex-chile-mcp/internal/prompts/cgr"
	"github.com/alvarosdev/lex-chile-mcp/internal/server"
	"github.com/alvarosdev/lex-chile-mcp/internal/tools"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	// Read all configuration once at startup — never in hot paths.
	cfg := server.LoadConfig()
	if err := cfg.Validate(); err != nil {
		logger.Error("Invalid configuration", "error", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(cfg); err != nil {
			logger.Error("Unhealthy", "error", err)
			os.Exit(1)
		}
		return
	}

	logger.Info("Starting Lex Chile MCP Server",
		"transport", cfg.Transport,
	)

	// Load the API resources contract once at startup — fail fast on an
	// invalid contract. The contract is baked into the binary via go:embed
	// (internal/config/api.resources.yaml), never by hot-reload.
	resources, err := config.LoadEmbedded()
	if err != nil {
		logger.Error("Invalid embedded API resources contract", "error", err)
		os.Exit(1)
	}
	logger.Info("API resources loaded", "resources", len(resources.Resources))

	// Load the curated prompts once at startup — baked via go:embed per domain.
	bcnPS, err := bcnPrompts.LoadEmbedded()
	if err != nil {
		logger.Error("Invalid embedded BCN prompts contract", "error", err)
		os.Exit(1)
	}
	cgrPS, err := cgrPrompts.LoadEmbedded()
	if err != nil {
		logger.Error("Invalid embedded CGR prompts contract", "error", err)
		os.Exit(1)
	}
	logger.Info("Prompts loaded", "bcn", len(bcnPrompts.ToolNames()), "cgr", len(cgrPrompts.ToolNames()))

	// Build the process-wide law client (the injected singleton) and
	// register all tools with it.
	lawClient := bcn.NewClient(resources, logger)
	cgrClient := cgr.NewClient(resources, logger)

	// Create MCP server and register tools and prompts.
	srv := server.New(logger)
	tools.RegisterTools(srv, lawClient)
	tools.RegisterCgrTools(srv, cgrClient)
	bcnPrompts.RegisterPrompts(srv, bcnPS)
	cgrPrompts.RegisterPrompts(srv, cgrPS)
	ctx, cancel := signal.NotifyContext(context.Background(),
		syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	// After the first signal, a second one ends the process at once.
	context.AfterFunc(ctx, cancel)

	switch cfg.Transport {
	case "stdio":
		logger.Info("Starting stdio transport")
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			logger.Error("Server error", "error", err)
			os.Exit(1)
		}

	default: // "http", "streamable-http", "sse"
		if err := runHTTP(ctx, logger, srv, cfg); err != nil {
			logger.Error("HTTP server error", "error", err)
			os.Exit(1)
		}
	}
}

// drainTimeout bounds how long a shutdown waits for the requests in flight.
// Container runtimes kill the process 10 seconds after asking it to stop.
const drainTimeout = 8 * time.Second

// runHTTP serves streamable HTTP until ctx ends.
func runHTTP(ctx context.Context, logger *slog.Logger, srv *mcp.Server, cfg server.Config) error {
	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, cfg.Port))
	if err != nil {
		return err
	}
	if cfg.AuthToken != "" {
		logger.Info("Authentication enabled — Bearer token required")
	} else if !cfg.Loopback() {
		logger.Warn("Listening beyond this machine without authentication: anyone who reaches the port can use the server. Set MCP_AUTH_TOKEN or publish the port on 127.0.0.1 only",
			"host", cfg.Host)
	}
	logger.Info("Listening", "addr", listener.Addr().String(), "path", cfg.MCPPath())
	return serve(ctx, logger, listener, newHandler(srv, cfg), drainTimeout)
}

// newHandler routes the MCP endpoint and /health.
func newHandler(srv *mcp.Server, cfg server.Config) http.Handler {
	var handler http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			// Browsers attach the origin of the page: a site that the user
			// visits must not reach this server. MCP clients send none.
			CrossOriginProtection: http.NewCrossOriginProtection(),
		},
	)
	if cfg.AuthToken != "" {
		handler = staticTokenAuthMiddleware(cfg.AuthToken)(handler)
	}
	mux := http.NewServeMux()
	mux.Handle(cfg.MCPPath(), handler)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "healthy"})
	})
	return mux
}

// serve runs the HTTP server until ctx ends, then returns once the requests
// in flight finish or drain expires.
func serve(ctx context.Context, logger *slog.Logger, listener net.Listener, handler http.Handler, drain time.Duration) error {
	httpSrv := &http.Server{
		Handler:           limitBodyTime(handler, 10*time.Second),
		ReadHeaderTimeout: 5 * time.Second, // anti-Slowloris
		// No ReadTimeout nor WriteTimeout: they would cut the event streams
		// and the slow tool calls. limitBodyTime bounds the request, and the
		// clients of BCN and CGR bound their operations.
		IdleTimeout: 120 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- httpSrv.Serve(listener) }()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	logger.Info("Shutting down HTTP server...")
	drainCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	if err := httpSrv.Shutdown(drainCtx); err != nil {
		// Open event streams never finish on their own: this is normal.
		logger.Info("Closing the connections still open", "reason", err)
		return httpSrv.Close()
	}
	return nil
}

// limitBodyTime bounds how long a client may take to send its body. It
// replaces http.Server.ReadTimeout, whose deadline stays on the connection
// after the body and cancels the calls that take longer to answer.
func limitBodyTime(next http.Handler, limit time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			conn := http.NewResponseController(w)
			_ = conn.SetReadDeadline(time.Now().Add(limit))
			r.Body = &timedBody{ReadCloser: r.Body, received: func() { _ = conn.SetReadDeadline(time.Time{}) }}
		}
		next.ServeHTTP(w, r)
	})
}

// timedBody reports when the whole body has arrived.
type timedBody struct {
	io.ReadCloser
	received func()
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.received()
	}
	return n, err
}

// healthcheck asks the running server for /health. The container image has
// no shell nor curl, so the binary checks itself.
func healthcheck(cfg server.Config) error {
	if cfg.Transport == "stdio" {
		return nil // nothing listens
	}
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(cfg.LocalHost(), cfg.Port) + "/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

// staticTokenAuthMiddleware wraps a handler with bearer-token auth against a
// static env-var token. The TokenInfo carries no Expiration (a static token
// is valid for the process lifetime), so AllowMissingExpiration MUST be set —
// otherwise the SDK rejects every request with "token missing expiration".
func staticTokenAuthMiddleware(token string) func(http.Handler) http.Handler {
	verifier := func(_ context.Context, tokenStr string, _ *http.Request) (*auth.TokenInfo, error) {
		if subtle.ConstantTimeCompare([]byte(tokenStr), []byte(token)) != 1 {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{}, nil
	}
	return auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	})
}
