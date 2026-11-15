package service

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type responseStatus struct {
	http.ResponseWriter
	status      int
	bytes       int
	writeFailed bool
}

func (w *responseStatus) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *responseStatus) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *responseStatus) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	w.writeFailed = w.writeFailed || err != nil
	return n, err
}

// No field may contain a raw URL, header, name, pattern, body or transport error.
type requestDiagnostic struct {
	id, api, exit, stage, code, reason, client, format, method string
	hwid, selectFilter, deselectFilter, routingHeader          bool
	upstreamStatus, upstreamBytes, count                       int
	fetchDuration, transformDuration                           time.Duration
}

func (d *requestDiagnostic) attrs() []any {
	return []any{
		"request_id", d.id, "method", d.method, "api", d.api, "exit", d.exit, "stage", d.stage,
		"code", d.code, "reason", d.reason, "client", d.client, "hwid_present", d.hwid,
		"select", d.selectFilter, "deselect", d.deselectFilter,
		"upstream_status", d.upstreamStatus, "upstream_bytes", d.upstreamBytes,
		"input_format", d.format, "routing_header", d.routingHeader,
		"fetch_ms", d.fetchDuration.Milliseconds(), "transform_ms", d.transformDuration.Milliseconds(),
		"connections", d.count,
	}
}

func (h *Handler) complete(ctx context.Context, d *requestDiagnostic, w *responseStatus, started time.Time) {
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	level := slog.LevelInfo
	if d.api == "health" || d.api == "status" {
		level = slog.LevelDebug
	}
	if status >= 400 {
		level = slog.LevelWarn
	}
	if status >= 500 || w.writeFailed {
		level = slog.LevelError
	}
	attrs := append(d.attrs(), "status", status, "response_bytes", w.bytes,
		"response_write_failed", w.writeFailed, "duration_ms", time.Since(started).Milliseconds())
	h.logger.Log(ctx, level, "request_complete", attrs...)
}

func newRequestDiagnostic(r *http.Request) *requestDiagnostic {
	method := r.Method
	if method != http.MethodGet && method != http.MethodHead {
		method = "other"
	}
	client := "other"
	ua := strings.ToLower(r.UserAgent())
	for _, family := range []string{"hiddify", "happ", "v2rayn", "sing-box", "clash"} {
		if strings.Contains(ua, family) {
			client = family
			break
		}
	}
	return &requestDiagnostic{id: rand.Text(), api: "unknown", stage: "routing", client: client, method: method,
		hwid: r.Header.Get("X-Hwid") != "", code: "ok"}
}

func inputFormat(body []byte) string {
	data := strings.TrimSpace(string(body))
	switch {
	case data == "":
		return "empty"
	case strings.HasPrefix(data, "["):
		return "json_array"
	case strings.HasPrefix(data, "{"):
		return "json_object"
	case strings.HasPrefix(data, "vless://"):
		return "vless"
	case strings.Contains(data, "://"):
		return "other_uri"
	default:
		return "base64_or_unknown"
	}
}
