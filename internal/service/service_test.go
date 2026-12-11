package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

const sourceURL = "https://provider.example/private/%2Ftoken?name=a%2Bb&x=1&x=2"
const vless = "vless://00000000-0000-4000-8000-000000000001@203.0.113.10:443?security=tls&sni=relay.example#Example"

func testExits() map[string]chain.Exit {
	return map[string]chain.Exit{"netherlands": {Outbound: chain.Object{"tag": "exit", "protocol": "vless", "settings": chain.Object{}}, Name: "Netherlands REALITY"}}
}

type fetchFunc func(context.Context, *url.URL, http.Header) (fetched, error)

func (f fetchFunc) Fetch(ctx context.Context, u *url.URL, h http.Header) (fetched, error) {
	return f(ctx, u, h)
}

func TestRawURLRoundTrip(t *testing.T) {
	for _, raw := range []string{sourceURL, strings.TrimPrefix(sourceURL, "https://")} {
		node, u, err := ParseSource("/netherlands/" + raw)
		if err != nil || node != "netherlands" || u.String() != sourceURL {
			t.Fatalf("raw URL changed: %v", err)
		}
	}
	for _, raw := range []string{"/LATVIA/" + sourceURL, "/netherlands/http://provider.example/path", "/netherlands/https://user:PRIVATE@provider.example/path", "/netherlands/https://provider.example:8443/path", "/netherlands/https://provider.example/path#PRIVATE", "/netherlands/%68ttps%3A%2F%2Fprovider.example/path", "/netherlands/https://provider.example/"} {
		if _, _, err := ParseSource(raw); err == nil {
			t.Fatalf("accepted invalid route %q", raw)
		}
	}
}

func TestHandlerFullSubscriptionAndPrivacy(t *testing.T) {
	h := New(testExits())
	called := false
	h.fetch = fetchFunc(func(ctx context.Context, u *url.URL, header http.Header) (fetched, error) {
		called = true
		if u.String() != sourceURL {
			t.Fatal("changed embedded URL")
		}
		if header.Get("X-Hwid") != "GENUINE-DEVICE" {
			t.Fatal("lost genuine HWID")
		}
		return fetched{Body: []byte(vless + "\n" + vless), Header: http.Header{"Subscription-Userinfo": []string{"upload=1; download=2; total=100"}, "Set-Cookie": []string{"PRIVATE-COOKIE"}}}, nil
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/netherlands/"+sourceURL, nil)
	req.Header.Set("X-Hwid", "GENUINE-DEVICE")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !called || resp.Header.Get("X-Double-Connections") != "2" {
		t.Fatalf("status=%d body=%s", resp.StatusCode, data)
	}
	if resp.Header.Get("Cache-Control") != "no-store, private" || resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("unsafe cache/cookie headers")
	}
	if resp.Header.Get("Subscription-Userinfo") == "" {
		t.Fatal("lost subscription metadata")
	}
	var configs []chain.Object
	if json.Unmarshal(data, &configs) != nil || len(configs) != 2 {
		t.Fatal("not all connections returned")
	}
	if strings.Contains(string(data), "GENUINE-DEVICE") || strings.Contains(string(data), "PRIVATE-COOKIE") || strings.Contains(string(data), "private/%2Ftoken") {
		t.Fatal("leaked request data into configs")
	}
}

func TestRejectBeforeFetchAndSanitizeErrors(t *testing.T) {
	h := New(testExits())
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		t.Fatal("unexpected upstream fetch")
		return fetched{}, nil
	})
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"GET", "/healthz", 404}, {"POST", "/netherlands/" + sourceURL, 405}, {"GET", "/other/" + sourceURL, 404}, {"GET", "/netherlands/http://provider.example/OTHER-PRIVATE", 404}, {"GET", "/netherlands/https://127.0.0.1/private", 502}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Fatalf("%s got %d want %d", tc.path, w.Code, tc.status)
		}
		if strings.Contains(w.Body.String(), "OTHER-PRIVATE") {
			t.Fatal("error leaked source URL")
		}
	}
	h = New(testExits())
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		return fetched{}, errors.New("failed SECRET URL and HWID")
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/netherlands/"+sourceURL, nil))
	if w.Code != 502 || strings.Contains(w.Body.String(), "SECRET") {
		t.Fatal("leaked upstream error")
	}
}

func TestNoDeviceCacheAndFailWholeSubscription(t *testing.T) {
	h := New(testExits())
	var ids []string
	h.fetch = fetchFunc(func(_ context.Context, _ *url.URL, header http.Header) (fetched, error) {
		ids = append(ids, header.Get("X-Hwid"))
		return fetched{Body: []byte(vless + "\ntrojan://PRIVATE@relay.example:443"), Header: http.Header{}}, nil
	})
	for _, id := range []string{"device-A", "device-B"} {
		r := httptest.NewRequest("GET", "/netherlands/"+sourceURL, nil)
		r.Header.Set("X-Hwid", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 422 || strings.Contains(w.Body.String(), "PRIVATE") || w.Header().Get("X-Double-Connections") != "" {
			t.Fatal("partial subscription or leaked credential")
		}
	}
	if strings.Join(ids, ",") != "device-A,device-B" {
		t.Fatal("device identities shared/cached")
	}
}

type staticResolver []netip.Addr

func (r staticResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r, nil
}

func TestSSRFProtection(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "100.100.100.200", "169.254.169.254", "172.16.1.1", "192.168.0.1", "0.0.0.0", "198.18.0.1", "192.0.2.1", "192.88.99.1", "224.0.0.1", "240.0.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "64:ff9b::7f00:1", "2002:7f00:1::", "2001:db8::1", "3fff::1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("allowed special IP %s", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("blocked public IP %s", ip)
		}
	}
	for _, ips := range []staticResolver{{netip.MustParseAddr("127.0.0.1")}, {netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("10.0.0.1")}} {
		conn, err := guardedDialer(ips)(context.Background(), "tcp", "provider.example:443")
		if conn != nil {
			conn.Close()
		}
		if err == nil {
			t.Fatal("dialed a forbidden/mixed DNS answer")
		}
	}
	if _, err := guardedDialer(staticResolver{})(context.Background(), "tcp", net.JoinHostPort("provider.example", "80")); err == nil {
		t.Fatal("allowed cleartext port")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetcherHeaderAllowlistAndNoProxy(t *testing.T) {
	f := newFetcher()
	transport := f.client.Transport.(*http.Transport)
	if transport.Proxy != nil {
		t.Fatal("inherits environment proxies")
	}
	f.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Hwid") != "ACTUAL" || r.Header.Get("User-Agent") != "Happ/actual" {
			t.Fatal("device headers changed")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Forwarded-For") != "" {
			t.Fatal("forwarded sensitive/untrusted headers")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(vless))}, nil
	})
	u, _ := url.Parse("https://provider.example/sub")
	_, err := f.Fetch(context.Background(), u, http.Header{"X-Hwid": []string{"ACTUAL"}, "User-Agent": []string{"Happ/actual"}, "Cookie": []string{"SECRET"}, "Authorization": []string{"SECRET"}, "X-Forwarded-For": []string{"SECRET"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"http://provider.example/sub", "https://127.0.0.1/sub", "https://provider.example:8443/sub"} {
		u, _ := url.Parse(raw)
		if allowedURL(u) {
			t.Fatal("allowed untrusted origin")
		}
	}
	initial, _ := http.NewRequest("GET", "https://provider.example/sub", nil)
	redirect, _ := http.NewRequest("GET", "https://other.example/sub", nil)
	if f.client.CheckRedirect(redirect, []*http.Request{initial}) == nil {
		t.Fatal("cross-origin redirect allowed")
	}
}

func TestConcurrencyAndRateLimits(t *testing.T) {
	h := New(testExits())
	start, release := make(chan struct{}, 4), make(chan struct{})
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		start <- struct{}{}
		<-release
		return fetched{}, errors.New("test complete")
	})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/netherlands/"+sourceURL, nil))
		})
	}
	for i := 0; i < 4; i++ {
		<-start
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/netherlands/"+sourceURL, nil))
	if w.Code != 503 {
		t.Fatalf("unbounded concurrency: %d", w.Code)
	}
	close(release)
	wg.Wait()
	h = New(testExits())
	for i := 0; i < 10; i++ {
		if !h.allowRate() {
			t.Fatal("unexpected rate limit")
		}
	}
	if h.allowRate() {
		t.Fatal("unbounded burst")
	}
}

func TestReadConfig(t *testing.T) {
	c := Config{Listen: "127.0.0.1:8090"}
	data, _ := json.Marshal(c)
	if _, err := ReadConfig(strings.NewReader(string(data))); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"unknown_setting":true}`, `{"listen":"0.0.0.0:8090"}`, string(data) + `{}`, strings.Replace(string(data), "127.0.0.1", "0.0.0.0", 1)} {
		if _, err := ReadConfig(strings.NewReader(raw)); err == nil {
			t.Fatal("accepted unsafe config")
		}
	}
	for _, raw := range []string{`{}`, `{"allowed_hosts":["old-provider.example"],"allowed_source_sha256":["obsolete-digest"]}`} {
		got, err := ReadConfig(strings.NewReader(raw))
		if err != nil || got.Listen != "127.0.0.1:8090" {
			t.Fatal("configuration still requires subscription authorization")
		}
	}
	public, err := ReadConfig(strings.NewReader(`{"listen":"0.0.0.0:8090","allow_public_listen":true}`))
	if err != nil || !public.AllowPublicListen || public.Listen != "0.0.0.0:8090" {
		t.Fatal("explicit non-loopback listener was rejected")
	}
}

func TestInternalStatusIsLocalOnly(t *testing.T) {
	h := New(testExits())
	for _, tc := range []struct {
		remote string
		status int
	}{{"127.0.0.1:12345", 200}, {"[::1]:12345", 200}, {"192.0.2.1:12345", 404}} {
		r := httptest.NewRequest("GET", "/internal/status", nil)
		r.RemoteAddr = tc.remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("remote %s got %d", tc.remote, w.Code)
		}
	}
}

func TestAllExitRoutesAndSubscriptionTitles(t *testing.T) {
	exits := testExits()
	for _, tc := range []struct{ node, name string }{{"netherlands-socks", "Netherlands SOCKS (TCP)"}, {"netherlands-timeweb-socks", "Netherlands Timeweb SOCKS (TCP)"}} {
		exits[tc.node] = chain.Exit{Name: tc.name, TCPOnly: true, Outbound: chain.Object{"tag": "exit", "protocol": "socks", "settings": chain.Object{"servers": []any{chain.Object{"address": "203.0.113.20", "port": 5432}}}}}
	}
	for node, exit := range exits {
		for _, original := range []string{"AllVPN", "base64:" + base64.StdEncoding.EncodeToString([]byte("Моя подписка")), ""} {
			h := New(exits)
			h.fetch = fetchFunc(func(_ context.Context, u *url.URL, header http.Header) (fetched, error) {
				if u.String() != sourceURL {
					t.Fatal("route changed source query/escaping")
				}
				return fetched{Body: []byte(vless), Header: http.Header{"Profile-Title": []string{original}}}, nil
			})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/"+node+"/"+sourceURL, nil))
			if w.Code != 200 {
				t.Fatalf("%s status %d", node, w.Code)
			}
			title, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(w.Header().Get("Profile-Title"), "base64:"))
			if err != nil || !strings.Contains(string(title), " + "+exit.Description()) {
				t.Fatal("wrong subscription exit/routing title")
			}
			name := original
			if original == "" {
				name = "Subscription"
			} else if strings.HasPrefix(original, "base64:") {
				name = "Моя подписка"
			}
			if !strings.HasPrefix(string(title), name+" + ") {
				t.Fatal("lost original subscription title")
			}
			if !strings.Contains(w.Header().Get("Content-Disposition"), node) {
				t.Fatal("wrong download name")
			}
			var configs []chain.Object
			if json.Unmarshal(w.Body.Bytes(), &configs) != nil || !strings.Contains(configs[0]["remarks"].(string), exit.Description()) {
				t.Fatal("connection name does not identify actual exit/routing")
			}
		}
		_, u, err := ParseSource("/" + node + "/" + strings.TrimPrefix(sourceURL, "https://"))
		if err != nil || u.String() != sourceURL {
			t.Fatal("different source URL for exit alias")
		}
	}
}

func TestUnrecognizedPathsDiscloseNoRoutes(t *testing.T) {
	h := New(testExits())
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		t.Fatal("unexpected fetch")
		return fetched{}, nil
	})
	for _, path := range []string{"/", "/?query=1", "/unknown", "/latvia/" + sourceURL, "/netherlands/", "/netherlands-socks/" + sourceURL} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "not found" {
			t.Fatalf("route hint on unrecognized path: %d %q", w.Code, w.Body.String())
		}
	}
}

func TestHealthIsLocalOnly(t *testing.T) {
	for _, tc := range []struct {
		remote string
		status int
	}{{"127.0.0.1:12345", 200}, {"[::1]:12345", 200}, {"192.0.2.1:12345", 404}} {
		h := New(testExits())
		r := httptest.NewRequest("GET", "/healthz", nil)
		r.RemoteAddr = tc.remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal("health route exposed externally")
		}
	}
}

func TestUnlistedSubscriptionCanBeConverted(t *testing.T) {
	h := New(testExits())
	fetchedNewSource := false
	h.fetch = fetchFunc(func(_ context.Context, u *url.URL, _ http.Header) (fetched, error) {
		fetchedNewSource = u.Hostname() == "new-provider.example" && u.Path == "/different-subscription"
		return fetched{Body: []byte(vless), Header: http.Header{}}, nil
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/netherlands/new-provider.example/different-subscription", nil))
	if w.Code != http.StatusOK || !fetchedNewSource {
		t.Fatalf("new public subscription denied: status=%d fetch_called=%v", w.Code, fetchedNewSource)
	}
}

func TestFetcherAcceptsUnlistedPublicOrigin(t *testing.T) {
	f := newFetcher()
	called := false
	f.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called = r.URL.Hostname() == "new-provider.example"
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(vless))}, nil
	})
	u, _ := url.Parse("https://new-provider.example/different-subscription")
	_, err := f.Fetch(context.Background(), u, http.Header{})
	if err != nil || !called {
		t.Fatalf("unlisted public origin denied: fetch_called=%v err=%v", called, err)
	}
}

func FuzzParseSource(f *testing.F) {
	for _, seed := range []string{"/netherlands/" + sourceURL, "/", "//", "/netherlands/https://[::1]/private", "/netherlands/https://x/%zz"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) { _, _, _ = ParseSource(raw) })
}
