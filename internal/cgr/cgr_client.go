// Package cgr provides the Contraloría General de la República client:
// search and retrieval of dictámenes via contraloria.cl/apibusca.
// All HTTP behavior (timeout, retry, circuit breaker) is configured per
// resource from the api.resources.yaml contract — no hardcoded URLs or
// policies in code. Mirrors internal/bcn patterns with clean-directo
// sanitization and LRU without ETag (CGR does not send ETag).
package cgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
	"resty.dev/v3"

	"github.com/alvarosdev/lex-chile-mcp/internal/config"
	"github.com/alvarosdev/lex-chile-mcp/internal/upstream"
)

// Resource ids in api.resources.yaml.
const (
	resourceCgrSearch = "cgr_search"
	resourceCgrCount  = "cgr_count"
)

var allowedSources = []string{"dictamenes", "instructivos", "contable", "auditoria", "legislacion", "cuentas", "consolidados", "web", "todos"}

const (
	// operationLimit bounds one operation: waiting for its turn, attempts
	// and backoff. MCP clients usually give up after 60 seconds.
	operationLimit = 50 * time.Second

	// Results by date change during the day; documents seldom change.
	searchTTL   = 5 * time.Minute
	documentTTL = 10 * time.Minute

	cacheMax      = 100
	cacheMaxHeavy = 20 // auditoria and legislacion: large documents
)

// Errors per type.
var (
	ErrDictamenNotFound    = errors.New("dictamen not found")
	ErrInstructivoNotFound = errors.New("instructivo not found")
	ErrContableNotFound    = errors.New("contable not found")
	ErrAuditoriaNotFound   = errors.New("auditoria not found")
	ErrConsolidadoNotFound = errors.New("consolidado not found")
	ErrCuentaNotFound      = errors.New("cuenta not found")
	ErrLegislacionNotFound = errors.New("legislacion not found")

	errResponseTooLarge = errors.New("response too large")
	errBusy             = errors.New("too many requests waiting for contraloria.cl, try again in a minute")
)

// CgrClient defines the operations the MCP tools need from the CGR API.
type CgrClient interface {
	Search(ctx context.Context, params SearchParams) (SearchResponse, error)
	SearchDictamenes(ctx context.Context, params SearchParams) (SearchResponse, error)
	GetDictamen(ctx context.Context, dictamenID string) (DictamenFull, error)
	GetInstructivo(ctx context.Context, instructivoID string) (InstructivoFull, error)
	GetContable(ctx context.Context, contableID string) (ContableFull, error)
	GetAuditoria(ctx context.Context, auditoriaID string) (AuditoriaFull, error)
	GetConsolidado(ctx context.Context, consolidadoID string) (ConsolidadoFull, error)
	GetCuenta(ctx context.Context, cuentaID string) (CuentaFull, error)
	GetLegislacion(ctx context.Context, legislacionID string) (LegislacionFull, error)
	CountJurisprudencia(ctx context.Context, query string, exactSearch bool) (CountResponse, error)
}

// Client implements CgrClient over resty, with one *resty.Client per
// resource — resty's circuit breaker is client-level. Clients are built
// once in NewClient and reused for every request.
type Client struct {
	logger        *slog.Logger
	resources     *config.Resources
	clients       map[string]*resty.Client
	flights       singleflight.Group
	searches      *upstream.Cache[SearchResponse]
	dictamenes    *upstream.Cache[DictamenFull]
	instructivos  *upstream.Cache[InstructivoFull]
	contables     *upstream.Cache[ContableFull]
	auditorias    *upstream.Cache[AuditoriaFull]
	consolidados  *upstream.Cache[ConsolidadoFull]
	cuentas       *upstream.Cache[CuentaFull]
	legislaciones *upstream.Cache[LegislacionFull]
	counts        *upstream.Cache[CountResponse]
}

// NewClient builds a Client from the resources contract.
func NewClient(resources *config.Resources, logger *slog.Logger) *Client {
	c := &Client{
		logger:        logger,
		resources:     resources,
		clients:       make(map[string]*resty.Client, len(resources.Resources)),
		searches:      upstream.NewCache[SearchResponse](cacheMax, searchTTL),
		dictamenes:    upstream.NewCache[DictamenFull](cacheMax, documentTTL),
		instructivos:  upstream.NewCache[InstructivoFull](cacheMax, documentTTL),
		contables:     upstream.NewCache[ContableFull](cacheMax, documentTTL),
		auditorias:    upstream.NewCache[AuditoriaFull](cacheMaxHeavy, documentTTL),
		consolidados:  upstream.NewCache[ConsolidadoFull](cacheMax, documentTTL),
		cuentas:       upstream.NewCache[CuentaFull](cacheMax, documentTTL),
		legislaciones: upstream.NewCache[LegislacionFull](cacheMaxHeavy, documentTTL),
		counts:        upstream.NewCache[CountResponse](cacheMax, documentTTL),
	}
	// Both resources are the same service, so they share the pacer: the
	// longest interval applies.
	pacer := upstream.NewPacer(time.Duration(max(
		resources.Resources[resourceCgrSearch].MinInterval,
		resources.Resources[resourceCgrCount].MinInterval,
	)))
	for _, name := range []string{resourceCgrSearch, resourceCgrCount} {
		if res, ok := resources.Resources[name]; ok {
			c.clients[name] = c.newRestyClient(name, res, pacer)
		}
	}
	return c
}

func (c *Client) newRestyClient(name string, res config.Resource, pacer resty.RateLimiter) *resty.Client {
	breaker := upstream.NewBreaker(res.CircuitBreaker)
	client := resty.New()
	if pacer != nil {
		client.SetRateLimiter(pacer)
	}
	return client.
		SetTransport(upstream.CountFailures(client.Transport(), breaker)).
		SetBaseURL(res.URL).
		SetTimeout(time.Duration(res.Timeout)).
		SetRetryAllowNonIdempotent(true).
		SetCircuitBreaker(breaker).
		OnError(func(req *resty.Request, err error) {
			c.logger.Debug("cgr request attempt failed",
				"resource", name,
				"error", err,
			)
		})
}

var retryConditions = []resty.RetryConditionFunc{
	resty.RetryConditionStatus5XX,
	resty.RetryConditionStatusZero,
	func(resp *resty.Response, err error) bool {
		return resp != nil && resp.StatusCode() == http.StatusTooManyRequests
	},
}

func searchCacheKey(p SearchParams) string {
	return fmt.Sprintf("search:%s|%s|%t|%s|%d", p.Source, p.Query, p.ExactSearch, p.Order, p.Page)
}

func countCacheKey(query string, exact bool) string {
	return fmt.Sprintf("count:%s|%t", query, exact)
}

// validOrder reports whether order is one of the allowed values.
func validOrder(order string) bool {
	return order == "date" || order == "dateasc" || order == "score"
}

func validSource(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	if strings.Contains(s, "/") || strings.Contains(s, ".") || strings.Contains(s, "%") || strings.Contains(s, "?") || strings.Contains(s, "#") {
		return false
	}
	return slices.Contains(allowedSources, s)
}

func validQuery(q string) (string, bool) {
	runes := []rune(q)
	if len(runes) > 500 {
		return string(runes[:500]), true
	}
	return q, false
}

func validPage(page int) error {
	if page < 1 {
		return fmt.Errorf("page must be >= 1")
	}
	if page > 500 {
		return fmt.Errorf("page must be <= 500")
	}
	return nil
}

func truncateLogQuery(q string) string {
	if runes := []rune(q); len(runes) > 80 {
		return string(runes[:80]) + "..."
	}
	return q
}

// policyForSource returns the time that one attempt may take and the retries
// of a source. The heavy sources answer with several MB.
func policyForSource(source string) (time.Duration, config.Retry) {
	retry := config.Retry{
		Attempts:   3,
		Backoff:    config.Duration(500 * time.Millisecond),
		MaxBackoff: config.Duration(5 * time.Second),
	}
	switch source {
	case "contable", "instructivos", "consolidados", "cuentas":
		return 10 * time.Second, retry
	case "auditoria", "legislacion":
		retry.Attempts = 2
		return 15 * time.Second, retry
	}
	return 12 * time.Second, retry
}

func (c *Client) searchPath(source string) string {
	res, ok := c.resources.Resources[resourceCgrSearch]
	if !ok {
		return "/apibusca/search/" + source
	}
	base := res.Path
	suffix := "/" + source
	if strings.HasSuffix(base, suffix) {
		return base
	}
	if strings.HasPrefix(base, "/apibusca/search/") {
		idx := strings.LastIndex(base, "/")
		return base[:idx] + suffix
	}
	// base is "/apibusca/search" -> append
	return base + suffix
}

// Search is the generic multi-source search. It validates Source, Order, Page
// and query length before any I/O, then checks cache, then singleflight.
func (c *Client) Search(ctx context.Context, params SearchParams) (SearchResponse, error) {
	if params.Source == "" {
		params.Source = "dictamenes"
	}
	params.Source = strings.ToLower(strings.TrimSpace(params.Source))
	if !validSource(params.Source) {
		return SearchResponse{}, fmt.Errorf("invalid source %q", params.Source)
	}
	if params.Order == "" {
		params.Order = "date"
	}
	if !validOrder(params.Order) {
		return SearchResponse{}, fmt.Errorf("invalid order %q: must be date, dateasc or score", params.Order)
	}
	if params.Page == 0 {
		params.Page = 1
	}
	if err := validPage(params.Page); err != nil {
		return SearchResponse{}, err
	}
	if q, truncated := validQuery(params.Query); truncated {
		c.logger.Warn("cgr search query truncated", "original_len", len([]rune(params.Query)), "truncated_len", 500, "query", truncateLogQuery(q))
		params.Query = q
	}
	key := searchCacheKey(params)
	if v, ok := c.searches.Get(key); ok {
		return v, nil
	}
	return upstream.Share(ctx, &c.flights, key, operationLimit, func(ctx context.Context) (SearchResponse, error) {
		return c.searchOnce(ctx, params, key)
	})
}

// SearchDictamenes is an alias that calls Search with Source=dictamenes if caller didn't set Source.
func (c *Client) SearchDictamenes(ctx context.Context, params SearchParams) (SearchResponse, error) {
	if params.Source == "" {
		params.Source = "dictamenes"
	}
	return c.Search(ctx, params)
}

type cgrSearchRequest struct {
	Search      string `json:"search"`
	ExactSearch bool   `json:"exact_search"`
	Options     []any  `json:"options"`
	Order       string `json:"order"`
	DateName    string `json:"date_name"`
	Source      string `json:"source"`
	Page        int    `json:"page"`
}

// Response size limits, enforced while the body is read.
const (
	maxSearchBytes = 6 << 20
	maxCountBytes  = 1 << 20
)

// searchRequest sends one search to the source endpoint and returns the body.
func (c *Client) searchRequest(ctx context.Context, params SearchParams, maxBytes int64) ([]byte, error) {
	timeout, retry := policyForSource(params.Source)
	return c.post(ctx, resourceCgrSearch, c.searchPath(params.Source), cgrSearchRequest{
		Search:      params.Query,
		ExactSearch: params.ExactSearch,
		Options:     []any{},
		Order:       params.Order,
		DateName:    "fecha_documento",
		Source:      params.Source,
		Page:        params.Page - 1, // the API is 0-indexed
	}, timeout, retry, maxBytes)
}

// post is the only place that calls the CGR API: headers, retries, status
// mapping and a hard limit on the body size.
func (c *Client) post(ctx context.Context, resource, path string, body any, timeout time.Duration, retry config.Retry, maxBytes int64) ([]byte, error) {
	client, ok := c.clients[resource]
	if !ok {
		return nil, fmt.Errorf("resource %q not configured", resource)
	}
	resp, err := client.R().
		SetContext(ctx).
		SetTimeout(timeout). // per attempt; ctx bounds the whole operation
		SetHeader("Accept", "application/json").
		SetHeader("Content-Type", "application/json").
		SetHeader("Origin", "https://www.contraloria.cl").
		SetHeader("Accept-Encoding", "gzip").
		SetBody(body).
		SetRetryCount(retry.Attempts).
		SetRetryWaitTime(time.Duration(retry.Backoff)).
		SetRetryMaxWaitTime(time.Duration(retry.MaxBackoff)).
		SetRetryConditions(retryConditions...).
		SetResponseDoNotParse(true).
		Post(path)
	if errors.Is(err, resty.ErrRateLimitExceeded) {
		return nil, errBusy
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.IsStatusFailure() {
		if resp.StatusCode() == http.StatusTooManyRequests {
			c.logger.Warn("cgr 429", "resource", resource, "retry_after", resp.Header().Get("Retry-After"))
		}
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode())
	}
	if n, err := strconv.ParseInt(resp.Header().Get("Content-Length"), 10, 64); err == nil && n > maxBytes {
		return nil, errResponseTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, errResponseTooLarge
	}
	return data, nil
}

func (c *Client) searchOnce(ctx context.Context, params SearchParams, key string) (SearchResponse, error) {
	data, err := c.searchRequest(ctx, params, maxSearchBytes)
	if err != nil {
		c.logger.Error("cgr search failed", "error", err, "source", params.Source, "query", truncateLogQuery(params.Query))
		return SearchResponse{}, fmt.Errorf("search cgr: %w", err)
	}
	var envelope cgrSearchEnvelope[json.RawMessage]
	if err := json.Unmarshal(data, &envelope); err != nil {
		return SearchResponse{}, fmt.Errorf("search cgr: decode failed: %w", err)
	}
	total := envelope.Hits.Total.Value
	results := make([]DictamenSummary, 0, len(envelope.Hits.Hits))
	skipped := 0
	for _, h := range envelope.Hits.Hits {
		summary, err := projectHit(h, params.Source)
		if err != nil {
			skipped++
			c.logger.Warn("cgr hit skipped", "source", params.Source, "id", h.ID, "error", err)
			continue
		}
		results = append(results, summary)
	}

	const pageSize = 20
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	hasMore := params.Page*pageSize < total

	out := SearchResponse{
		Results: results,
		Pagination: Pagination{
			Total:      total,
			Page:       params.Page,
			PageSize:   pageSize,
			TotalPages: totalPages,
			HasMore:    hasMore,
		},
		Skipped: skipped,
	}
	// Do not cache heavy responses >2MB
	if len(data) > 2<<20 && (params.Source == "auditoria" || params.Source == "legislacion") {
		c.logger.Debug("cgr search heavy not cached", "source", params.Source, "size", len(data))
	} else {
		c.searches.Put(key, out)
	}
	c.logger.Debug("cgr search ok",
		"query", truncateLogQuery(params.Query),
		"source", params.Source,
		"results", len(results),
		"total", total,
		"page", params.Page,
	)
	return out, nil
}

// CountJurisprudencia calls POST /apibusca/count/todos and returns
// the cross-type aggregation buckets.
func (c *Client) CountJurisprudencia(ctx context.Context, query string, exactSearch bool) (CountResponse, error) {
	if q, truncated := validQuery(query); truncated {
		c.logger.Warn("cgr count query truncated", "original_len", len([]rune(query)), "query", truncateLogQuery(q))
		query = q
	}
	key := countCacheKey(query, exactSearch)
	if v, ok := c.counts.Get(key); ok {
		return v, nil
	}
	return upstream.Share(ctx, &c.flights, key, operationLimit, func(ctx context.Context) (CountResponse, error) {
		return c.countOnce(ctx, query, exactSearch, key)
	})
}

type cgrCountRequest struct {
	Search      string `json:"search"`
	ExactSearch bool   `json:"exact_search"`
}

func (c *Client) countOnce(ctx context.Context, query string, exactSearch bool, key string) (CountResponse, error) {
	res, ok := c.resources.Resources[resourceCgrCount]
	if !ok {
		return CountResponse{}, fmt.Errorf("resource %q not configured", resourceCgrCount)
	}
	body := cgrCountRequest{
		Search:      query,
		ExactSearch: exactSearch,
	}
	data, err := c.post(ctx, resourceCgrCount, res.Path, body, time.Duration(res.Timeout), res.Retry, maxCountBytes)
	if err != nil {
		c.logger.Error("cgr count failed", "error", err, "query", truncateLogQuery(query))
		return CountResponse{}, fmt.Errorf("count jurisprudencia: %w", err)
	}
	var wire cgrCountResponse
	if err := json.Unmarshal(data, &wire); err != nil {
		return CountResponse{}, fmt.Errorf("count jurisprudencia: decode failed: %w", err)
	}
	buckets := make([]CountBucket, 0, len(wire.Aggregations.CountByType.Buckets))
	for _, b := range wire.Aggregations.CountByType.Buckets {
		buckets = append(buckets, CountBucket{Type: b.Key, Count: b.DocCount})
	}
	out := CountResponse{
		Query:   query,
		Total:   wire.Hits.Total.Value,
		Buckets: buckets,
	}
	c.counts.Put(key, out)
	c.logger.Debug("cgr count ok", "query", truncateLogQuery(query), "total", out.Total)
	return out, nil
}
