// Package server provides the lex-chile-mcp server setup and configuration.
package server

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alvarosdev/lex-chile-mcp/internal/version"
)

// Config holds all runtime configuration read from environment variables.
type Config struct {
	Transport string
	Host      string
	Port      string
	Path      string
	AuthToken string
}

// LoadConfig reads configuration from environment variables.
// Call once at startup — never in hot paths.
func LoadConfig() Config {
	cfg := Config{
		Transport: envOrDefault("MCP_TRANSPORT", "http"),
		Host:      envOrDefault("MCP_HOST", "127.0.0.1"),
		Port:      envOrDefault("MCP_PORT", "8000"),
		Path:      os.Getenv("MCP_PATH"),
		AuthToken: os.Getenv("MCP_AUTH_TOKEN"),
	}
	return cfg
}

// Validate rejects the values that would start a different server than the one
// asked for, or stop it with an obscure error.
func (c Config) Validate() error {
	switch c.Transport {
	case "stdio":
		return nil
	case "http", "streamable-http", "sse":
	default:
		return fmt.Errorf("MCP_TRANSPORT %q is not valid: use http or stdio", c.Transport)
	}
	path := c.MCPPath()
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " {}?#") || strings.Contains(path, "//") {
		return fmt.Errorf("MCP_PATH %q is not valid: use a path such as /mcp", c.Path)
	}
	if path == "/health" {
		return fmt.Errorf("MCP_PATH cannot be /health: the server uses it")
	}
	return nil
}

// MCPPath is the path of the MCP endpoint.
func (c Config) MCPPath() string {
	if c.Path == "" {
		return "/mcp"
	}
	return c.Path
}

// Loopback reports whether only this machine can reach the server.
func (c Config) Loopback() bool {
	if strings.EqualFold(c.Host, "localhost") {
		return true
	}
	ip := net.ParseIP(c.Host)
	return ip != nil && ip.IsLoopback()
}

// LocalHost is the address to reach the server from this machine.
func (c Config) LocalHost() string {
	if ip := net.ParseIP(c.Host); ip != nil && ip.IsUnspecified() {
		return "localhost"
	}
	return c.Host
}

func envOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

// New creates a new MCP server. Tools must be registered by the caller
// before starting the server.
func New(logger *slog.Logger) *mcp.Server {
	opts := &mcp.ServerOptions{
		Instructions: "Chilean law (LeyChile/BCN) and administrative case law (Contraloría/CGR). " +
			"Always get ids from a search tool, never invent them. Laws: search_laws, get_law_summary, " +
			"find_in_norm, get_law(section_id). Contraloría: search_cgr, then the get_cgr_* tool of the " +
			"source of the result. Long documents arrive in parts. Cite the official URL. " +
			"This is information, not legal advice.",
		Logger: logger,
		// KeepAlive detects abandoned sessions and cleans up goroutines
		// (mitigates SDK goroutine leak in streamable HTTP, issue #499).
		KeepAlive:                 5 * time.Minute,
		KeepAliveFailureThreshold: 3,
	}

	return mcp.NewServer(
		&mcp.Implementation{
			Name:    "lex-chile-mcp-server",
			Title:   "Lex Chile MCP Server",
			Version: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(version.Version), "v")),
		},
		opts,
	)
}
