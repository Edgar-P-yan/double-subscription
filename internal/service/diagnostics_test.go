package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRequestDiagnosticsAndSecretExclusion(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, code string
		fetchError             error
		panicFetch             bool
		status, upstreamStatus int
	}{
		{name: "success", body: vless, code: "ok", status: 200, upstreamStatus: 200},
		{name: "conversion", body: "trojan://SECRET-PASSWORD@relay.example:443#SECRET-NAME", code: "conversion_failed", status: 422, upstreamStatus: 200},
		{name: "filter", path: "/v1/select=SECRET-PATTERN/HOP2/netherlands/HOP1/", body: vless, code: "conversion_failed", status: 422, upstreamStatus: 200},
		{name: "limit", fetchError: &upstreamError{code: "upstream_http_status", status: 429}, code: "upstream_http_status", status: 502, upstreamStatus: 429},
		{name: "fetch", fetchError: errors.New("SECRET-TRANSPORT-URL"), code: "upstream_request_failed", status: 502},
		{name: "panic", panicFetch: true, code: "internal_error", status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			h := NewWithLogger(testExits(), logger)
			h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
				if tc.panicFetch {
					panic("SECRET-PANIC")
				}
				return fetched{Body: []byte(tc.body), Header: http.Header{"Profile-Title": {"SECRET-TITLE"}, "Set-Cookie": {"SECRET-COOKIE"}}}, tc.fetchError
			})
			path := tc.path
			if path == "" {
				path = "/netherlands/"
			}
			r := httptest.NewRequest("GET", path+"https://provider.example/SECRET-TOKEN?key=SECRET-QUERY", nil)
			r.Header.Set("User-Agent", "Hiddify/SECRET-UA")
			r.Header.Set("X-Hwid", "SECRET-HWID")
			r.Header.Set("Authorization", "SECRET-AUTH")
			r.Header.Set("X-Request-Id", "SECRET-REQUEST-ID")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status=%d", w.Code)
			}
			if strings.Contains(logs.String(), "SECRET") || strings.Contains(logs.String(), "provider.example") ||
				strings.Contains(logs.String(), "203.0.113.10") || strings.Contains(logs.String(), "00000000-0000-4000") {
				t.Fatal("logs contain request, response, transport or credential data")
			}
			var last map[string]any
			for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
				var event map[string]any
				if json.Unmarshal(line, &event) != nil || event["request_id"] != w.Header().Get("X-Request-Id") {
					t.Fatal("invalid JSON or uncorrelated event")
				}
				last = event
			}
			if last["msg"] != "request_complete" || last["code"] != tc.code ||
				last["status"] != float64(tc.status) || last["upstream_status"] != float64(tc.upstreamStatus) ||
				last["client"] != "hiddify" || last["hwid_present"] != true || last["duration_ms"] == nil {
				t.Fatal("missing useful diagnostic fields")
			}
			if w.Header().Get("X-Request-Id") == "" || last["request_id"] == "SECRET-REQUEST-ID" {
				t.Fatal("trusted an incoming request ID")
			}
			if tc.name == "conversion" && last["reason"] != "unsupported link; full Xray JSON, VLESS or Hysteria2 links are required" {
				t.Fatal("specific safe conversion reason was lost")
			}
		})
	}
}

func TestHealthLogsOnlyAtDebugAndRequestsGetUniqueIDs(t *testing.T) {
	var logs bytes.Buffer
	h := NewWithLogger(testExits(), slog.New(slog.NewJSONHandler(&logs, nil)))
	r := httptest.NewRequest("GET", "/healthz", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	a, b := httptest.NewRecorder(), httptest.NewRecorder()
	h.ServeHTTP(a, r)
	h.ServeHTTP(b, r)
	if logs.Len() != 0 || a.Header().Get("X-Request-Id") == b.Header().Get("X-Request-Id") {
		t.Fatal("health logs are noisy or request IDs are reused")
	}
}

type diagnosticTimeout struct{}

func (diagnosticTimeout) Error() string   { return "SECRET-TIMEOUT-URL" }
func (diagnosticTimeout) Timeout() bool   { return true }
func (diagnosticTimeout) Temporary() bool { return true }

func TestFetcherReportsSafeErrorCategories(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{diagnosticTimeout{}, "upstream_timeout"},
		{&tls.CertificateVerificationError{Err: errors.New("SECRET-CERTIFICATE-HOST")}, "upstream_tls_verification_failed"},
		{upstreamFailure("upstream_dns_failed"), "upstream_dns_failed"},
		{errors.New("SECRET-URL"), "upstream_request_failed"},
	} {
		f := newFetcher()
		f.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tc.err })
		u, _ := url.Parse("https://provider.example/SECRET")
		_, err := f.Fetch(context.Background(), u, nil)
		var detail *upstreamError
		if !errors.As(err, &detail) || detail.code != tc.code || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("lost safe upstream error classification")
		}
	}
	for _, status := range []int{403, 422, 429, 503} {
		f := newFetcher()
		f.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("SECRET-ERROR-BODY"))}, nil
		})
		u, _ := url.Parse("https://provider.example/SECRET")
		_, err := f.Fetch(context.Background(), u, nil)
		var detail *upstreamError
		if !errors.As(err, &detail) || detail.status != status || detail.code != "upstream_http_status" {
			t.Fatal("lost provider HTTP status")
		}
	}
}

func TestReadLoggingConfiguration(t *testing.T) {
	c, err := ReadConfig(strings.NewReader(`{"logging":{"output":"file","level":"debug","file":"/var/log/double/service.jsonl","max_size_mb":4,"max_backups":3,"max_age_days":7}}`))
	if err != nil || c.Logging.Output != "file" || c.Logging.MaxBackups != 3 {
		t.Fatal("file log configuration was not read")
	}
	for _, input := range []string{
		`{"logging":{"unknown":true}}`, `{"logging":{"output":"file","file":"relative"}}`,
		`{"logging":{"level":"invalid"}}`, `{"logging":{"max_size_mb":-1}}`,
	} {
		if _, err := ReadConfig(strings.NewReader(input)); err == nil {
			t.Fatal("accepted invalid logging configuration")
		}
	}
}
