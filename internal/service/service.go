// Package service exposes the transformer over an HTTPS reverse proxy. It does
// not log request URLs, subscription contents, source addresses or device IDs.
package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

type Config struct {
	Listen              string   `json:"listen"`
	AllowedHosts        []string `json:"allowed_hosts"`
	AllowedSourceSHA256 []string `json:"allowed_source_sha256"`
}

func ReadConfig(r io.Reader) (Config, error) {
	var c Config
	d := json.NewDecoder(io.LimitReader(r, 65537))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil {
		return c, errors.New("invalid service configuration")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return c, errors.New("trailing service configuration")
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8090"
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return c, errors.New("service must listen on loopback behind TLS")
	}
	if len(c.AllowedHosts) == 0 || len(c.AllowedSourceSHA256) == 0 {
		return c, errors.New("host and subscription allowlists are required")
	}
	for _, host := range c.AllowedHosts {
		if host == "" || strings.ContainsAny(host, "/:@?# \\%") || host != strings.ToLower(host) {
			return c, errors.New("invalid allowed host")
		}
	}
	for _, value := range c.AllowedSourceSHA256 {
		b, err := hex.DecodeString(value)
		if err != nil || len(b) != sha256.Size {
			return c, errors.New("invalid subscription URL digest")
		}
	}
	return c, nil
}

// ParseSource intentionally reads the raw request target, not URL.Path, Query,
// ServeMux, or PathUnescape: embedded subscription escapes and queries must stay
// byte-for-byte intact. Both /netherlands/https://host/path?x=1&y=2 and
// /netherlands/host/path?x=1&y=2 work without encoding the whole URL.
func ParseSource(requestURI string) (string, *url.URL, error) {
	if len(requestURI) > 16384 || !strings.HasPrefix(requestURI, "/") {
		return "", nil, errors.New("invalid subscription route")
	}
	node, raw, ok := strings.Cut(strings.TrimPrefix(requestURI, "/"), "/")
	if !ok || !validNode(node) || raw == "" {
		return "", nil, errors.New("unknown exit node or missing subscription URL")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") ||
		strings.ContainsAny(u.Host, "\\%") || strings.ContainsAny(raw, "\r\n\t ") || u.Path == "" || u.Path == "/" {
		return "", nil, errors.New("expected an HTTPS subscription URL without userinfo or fragment")
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "443" {
		u.Host = u.Hostname()
	}
	return node, u, nil
}

// SourceHash hashes the canonical URL used for allowlisting; it is not an access
// token and does not replace protecting the bearer subscription URL itself.
func SourceHash(u *url.URL) string {
	sum := sha256.Sum256([]byte(u.String()))
	return hex.EncodeToString(sum[:])
}

type sourceFetcher interface {
	Fetch(context.Context, *url.URL, http.Header) (fetched, error)
}

type Handler struct {
	config          Config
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

func New(c Config, exits map[string]chain.Exit) *Handler {
	return &Handler{config: c, exits: exits, fetch: newFetcher(c.AllowedHosts), slots: make(chan struct{}, 4), tokens: 10, last: time.Now()}
}

func validNode(node string) bool {
	return node == "netherlands" || node == "netherlands-socks" || node == "netherlands-timeweb-socks"
}

// Encode Unicode titles consistently for Happ; never derive a fallback from the
// source URL because it contains a bearer token.
func subscriptionTitle(original string, exit chain.Exit) string {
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
	return "base64:" + base64.StdEncoding.EncodeToString([]byte(original+" + "+exit.Description()))
}

func (h *Handler) allowSource(u *url.URL) bool {
	hostAllowed := false
	for _, host := range h.config.AllowedHosts {
		hostAllowed = hostAllowed || u.Hostname() == host
	}
	actual := SourceHash(u)
	matched := 0
	for _, expected := range h.config.AllowedSourceSHA256 {
		matched |= subtle.ConstantTimeCompare([]byte(actual), []byte(expected))
	}
	return hostAllowed && matched == 1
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
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	defer func() {
		if recover() != nil {
			h.fail(w, 500, "internal conversion error")
		}
	}()
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		h.fail(w, 405, "method not allowed")
		return
	}
	if r.RequestURI == "/healthz" {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "127.0.0.1" && host != "::1" {
			h.fail(w, 404, "not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "{\"status\":\"ok\"}\n")
		}
		return
	}
	if r.RequestURI == "/internal/status" {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "127.0.0.1" && host != "::1" {
			h.fail(w, 404, "not found")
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
		h.fail(w, 429, "refresh rate exceeded; try again shortly")
		return
	}
	node, source, err := ParseSource(r.RequestURI)
	if err != nil {
		h.fail(w, 404, "not found")
		return
	}
	exit, enabled := h.exits[node]
	if !enabled {
		h.fail(w, 404, "not found")
		return
	}
	if !h.allowSource(source) {
		h.fail(w, 403, "forbidden")
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		h.fail(w, 503, "converter busy; retry shortly")
		return
	}
	upstream, err := h.fetch.Fetch(r.Context(), source, r.Header)
	if err != nil {
		h.fail(w, 502, "could not fetch the upstream subscription")
		return
	}
	for _, key := range metadataHeaders {
		if v := upstream.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	output, count, err := chain.Transform(upstream.Body, exit, upstream.Header.Get("Routing") != "" && upstream.Header.Get("Routing") != "happ://routing/off")
	if err != nil {
		// chain errors contain only static messages, never input or URLs.
		h.fail(w, 422, err.Error())
		return
	}
	if len(output) > 48<<20 {
		h.fail(w, 422, "transformed subscription exceeds size limit")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Profile-Title", subscriptionTitle(upstream.Header.Get("Profile-Title"), exit))
	w.Header().Set("Content-Disposition", "attachment; filename=double-"+node+".json")
	w.Header().Set("X-Double-Connections", jsonNumber(count))
	h.success.Add(1)
	h.lastCount.Store(uint64(count))
	h.lastSuccessUnix.Store(time.Now().Unix())
	if r.Method != http.MethodHead {
		_, _ = w.Write(output)
	}
}

func jsonNumber(n int) string { b, _ := json.Marshal(n); return string(b) }
