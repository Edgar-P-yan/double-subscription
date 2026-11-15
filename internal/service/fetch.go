package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const MaxInput = 8 << 20

// Only fixed codes and numeric HTTP statuses cross into logs, never the wrapped
// URL/network error returned by net/http.
type upstreamError struct {
	code   string
	status int
}

func (e *upstreamError) Error() string { return e.code }

func upstreamFailure(code string) error { return &upstreamError{code: code} }

var blockedNetworks = func() []netip.Prefix {
	var result []netip.Prefix
	for _, cidr := range strings.Fields("0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		result = append(result, netip.MustParsePrefix(cidr))
	}
	return result
}()

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, network := range blockedNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

type resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

// Resolve and validate every answer, then dial the validated IP itself. There is
// no second DNS lookup (DNS-rebinding/TOCTOU), and environment proxies are unused.
func guardedDialer(r resolver) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, upstreamFailure("upstream_address_blocked")
		}
		ips, err := r.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, upstreamFailure("upstream_dns_failed")
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, upstreamFailure("upstream_non_public_address")
			}
		}
		dialer := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		for _, ip := range ips {
			conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
		}
		return nil, upstreamFailure("upstream_connect_failed")
	}
}

type fetched struct {
	Body   []byte
	Header http.Header
}

type fetcher struct {
	client *http.Client
}

func newFetcher() *fetcher {
	f := &fetcher{}
	f.client = &http.Client{
		Transport: &http.Transport{
			Proxy: nil, DialContext: guardedDialer(net.DefaultResolver),
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2: true, TLSHandshakeTimeout: 5 * time.Second,
			ResponseHeaderTimeout: 12 * time.Second, MaxResponseHeaderBytes: 32 << 10,
			MaxIdleConns: 16, MaxIdleConnsPerHost: 4, MaxConnsPerHost: 8,
			IdleConnTimeout: 30 * time.Second,
		},
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 || !allowedURL(req.URL) || !strings.EqualFold(req.URL.Hostname(), via[0].URL.Hostname()) {
				return upstreamFailure("upstream_redirect_blocked")
			}
			return nil
		},
	}
	return f
}

func allowedURL(u *url.URL) bool {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		return publicIP(ip)
	}
	// Hostnames are resolved and every answer validated by guardedDialer before
	// connecting; no subscription-specific host or URL authorization remains.
	return true
}

var deviceHeaders = []string{
	"User-Agent", "X-Hwid", "X-Device-Os", "X-Ver-Os", "X-Device-Model", "X-Client-Version",
}

func (f *fetcher) Fetch(ctx context.Context, u *url.URL, headers http.Header) (fetched, error) {
	if !allowedURL(u) {
		return fetched{}, upstreamFailure("upstream_address_blocked")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fetched{}, upstreamFailure("upstream_request_invalid")
	}
	for _, key := range deviceHeaders {
		if value := headers.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	// No synthetic HWID, shared identity, or cookies. Happ's genuine device headers
	// are used only for this request and never persisted or cached.
	req.Header.Set("Accept", "application/json, text/plain;q=0.9")
	resp, err := f.client.Do(req)
	if err != nil {
		var detail *upstreamError
		if errors.As(err, &detail) {
			return fetched{}, detail
		}
		var networkError net.Error
		var certificateError *tls.CertificateVerificationError
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			return fetched{}, upstreamFailure("request_canceled")
		case errors.As(err, &networkError) && networkError.Timeout():
			return fetched{}, upstreamFailure("upstream_timeout")
		case errors.As(err, &certificateError):
			return fetched{}, upstreamFailure("upstream_tls_verification_failed")
		default:
			return fetched{}, upstreamFailure("upstream_request_failed")
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fetched{}, &upstreamError{code: "upstream_http_status", status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxInput+1))
	if err != nil {
		return fetched{}, &upstreamError{code: "upstream_read_failed", status: resp.StatusCode}
	}
	if len(body) > MaxInput {
		return fetched{}, &upstreamError{code: "upstream_too_large", status: resp.StatusCode}
	}
	return fetched{Body: body, Header: resp.Header.Clone()}, nil
}
