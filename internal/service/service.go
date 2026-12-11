// Package service exposes the transformer over HTTP, usually behind a TLS
// reverse proxy. It does not log request URLs, subscription contents, source
// addresses or device IDs.
package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
	"github.com/Edgar-P-yan/double-subscription/internal/logging"
)

type Config struct {
	Listen            string         `json:"listen"`
	AllowPublicListen bool           `json:"allow_public_listen"`
	Logging           logging.Config `json:"logging"`
}

func ReadConfig(r io.Reader) (Config, error) {
	var c Config
	// Accept old allowlist fields only for upgrade compatibility. They are ignored:
	// subscription authorization was explicitly removed by the operator.
	var document struct {
		Listen            string          `json:"listen"`
		AllowPublicListen bool            `json:"allow_public_listen"`
		Logging           logging.Config  `json:"logging"`
		LegacyHosts       json.RawMessage `json:"allowed_hosts"`
		LegacySources     json.RawMessage `json:"allowed_source_sha256"`
	}
	d := json.NewDecoder(io.LimitReader(r, 65537))
	d.DisallowUnknownFields()
	if d.Decode(&document) != nil {
		return c, errors.New("invalid service configuration")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return c, errors.New("trailing service configuration")
	}
	c.Listen = document.Listen
	c.AllowPublicListen = document.AllowPublicListen
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8090"
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil || (!c.AllowPublicListen && host != "127.0.0.1" && host != "::1") {
		return c, errors.New("non-loopback listen requires allow_public_listen")
	}
	c.Logging, err = document.Logging.Normalize()
	if err != nil {
		return c, err
	}
	return c, nil
}

type sourceFetcher interface {
	Fetch(context.Context, *url.URL, http.Header) (fetched, error)
}

type Handler struct {
	logger          *slog.Logger
	exits           map[string]chain.Exit
	fetch           sourceFetcher
	slots           chan struct{}
	mu              sync.Mutex
	tokens          float64
	last            time.Time
	success         atomic.Uint64
	failure         atomic.Uint64
	lastCount       atomic.Uint64
	lastSuccessUnix atomic.Int64
}

func New(exits map[string]chain.Exit) *Handler {
	return NewWithLogger(exits, nil)
}

func NewWithLogger(exits map[string]chain.Exit, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return &Handler{logger: logger, exits: exits, fetch: newFetcher(), slots: make(chan struct{}, 4), tokens: 10, last: time.Now()}
}

// Encode Unicode titles consistently for Happ; never derive a fallback from the
// source URL because it contains a bearer token.
func subscriptionTitle(original string, exit chain.Exit, options chain.TransformOptions) string {
	if strings.HasPrefix(original, "base64:") {
		encoded := strings.TrimPrefix(original, "base64:")
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
			if decoded, err := encoding.DecodeString(encoded); err == nil {
				original = string(decoded)
				break
			}
		}
	}
	if strings.TrimSpace(original) == "" {
		original = "Subscription"
	}
	return "base64:" + base64.StdEncoding.EncodeToString([]byte(options.AppendToTitle(original, exit)))
}

func (h *Handler) allowRate() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.tokens += now.Sub(h.last).Seconds() // 60 requests/minute, burst 10, globally.
	if h.tokens > 10 {
		h.tokens = 10
	}
	h.last = now
	if h.tokens < 1 {
		return false
	}
	h.tokens--
	return true
}

func (h *Handler) fail(w http.ResponseWriter, status int, message string) {
	h.failure.Add(1)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.Error(w, message, status)
}

var metadataHeaders = []string{
	"Subscription-Userinfo", "Subscription-Refill-Date", "Profile-Title", "Profile-Update-Interval",
	"Support-Url", "Profile-Web-Page-Url", "Announce", "Routing", "X-Hwid-Active", "X-Hwid-Not-Supported", "X-Hwid-Limit",
	"Subscription-Always-Hwid-Enable",
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	d := newRequestDiagnostic(r)
	record := &responseStatus{ResponseWriter: w}
	w = record
	w.Header().Set("X-Request-Id", d.id)
	fail := func(status int, code, reason string) {
		d.code, d.reason = code, reason
		h.fail(w, status, reason)
	}
	h.logger.DebugContext(r.Context(), "request_started", "request_id", d.id, "client", d.client, "hwid_present", d.hwid)
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	defer func() {
		if recover() != nil {
			// Never stringify a panic: it could contain a credential-bearing URL.
			fail(500, "internal_error", "internal conversion error")
		}
		h.complete(r.Context(), d, record, started)
	}()
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(405, "method_not_allowed", "method not allowed")
		return
	}
	if r.RequestURI == "/healthz" {
		d.api = "health"
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "127.0.0.1" && host != "::1" {
			fail(404, "not_found", "not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "{\"status\":\"ok\"}\n")
		}
		return
	}
	if r.RequestURI == "/internal/status" {
		d.api = "status"
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "127.0.0.1" && host != "::1" {
			fail(404, "not_found", "not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"successful_refreshes": h.success.Load(), "failed_requests": h.failure.Load(),
				"last_connection_count": h.lastCount.Load(), "last_success_unix": h.lastSuccessUnix.Load(),
			})
		}
		return
	}
	if !h.allowRate() {
		w.Header().Set("Retry-After", "5")
		fail(429, "rate_limited", "refresh rate exceeded; try again shortly")
		return
	}
	route, err := parseRoute(r.RequestURI)
	if err != nil {
		fail(404, "invalid_route", "not found")
		return
	}
	exit, enabled := h.exits[route.node]
	if route.inlineExit != nil {
		exit, enabled = *route.inlineExit, true
	}
	if !enabled {
		fail(404, "exit_not_configured", "not found")
		return
	}
	d.api = "legacy"
	if strings.HasPrefix(r.RequestURI, "/v1/") {
		d.api = "v1"
	}
	d.exit, d.selectFilter, d.deselectFilter = route.node, route.options.Select != "", route.options.Deselect != ""
	if !allowedURL(route.source) {
		fail(502, "source_blocked", "could not fetch the upstream subscription")
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		fail(503, "converter_busy", "converter busy; retry shortly")
		return
	}
	d.stage = "fetch"
	fetchStarted := time.Now()
	upstream, err := h.fetch.Fetch(r.Context(), route.source, r.Header)
	d.fetchDuration = time.Since(fetchStarted)
	if err != nil {
		code := "upstream_request_failed"
		var detail *upstreamError
		if errors.As(err, &detail) {
			code, d.upstreamStatus = detail.code, detail.status
		}
		fail(502, code, "could not fetch the upstream subscription")
		return
	}
	d.upstreamStatus = http.StatusOK
	d.upstreamBytes, d.format = len(upstream.Body), inputFormat(upstream.Body)
	d.routingHeader = upstream.Header.Get("Routing") != "" && upstream.Header.Get("Routing") != "happ://routing/off"
	h.logger.DebugContext(r.Context(), "upstream_complete", d.attrs()...)
	for _, key := range metadataHeaders {
		if v := upstream.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	d.stage = "transform"
	transformStarted := time.Now()
	output, count, err := chain.TransformWithOptions(upstream.Body, exit, d.routingHeader, route.options)
	d.transformDuration = time.Since(transformStarted)
	if err != nil {
		// chain errors contain only static messages, never input or URLs.
		fail(422, "conversion_failed", err.Error())
		return
	}
	if len(output) > 48<<20 {
		fail(422, "output_too_large", "transformed subscription exceeds size limit")
		return
	}
	d.count, d.stage = count, "complete"
	h.logger.DebugContext(r.Context(), "transform_complete", d.attrs()...)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Profile-Title", subscriptionTitle(upstream.Header.Get("Profile-Title"), exit, route.options))
	w.Header().Set("Content-Disposition", "attachment; filename=double-"+route.node+".json")
	w.Header().Set("X-Double-Connections", jsonNumber(count))
	h.success.Add(1)
	h.lastCount.Store(uint64(count))
	h.lastSuccessUnix.Store(time.Now().Unix())
	if r.Method != http.MethodHead {
		_, _ = w.Write(output)
	}
}

func jsonNumber(n int) string { b, _ := json.Marshal(n); return string(b) }
