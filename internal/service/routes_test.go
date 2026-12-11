package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

func TestV1RawHopRoutes(t *testing.T) {
	source := "https://provider.example/private/%2Ftoken?format=xray&key=a+b%2B%26&select=ignored&deselect=ignored&HOP2=ordinary"
	for _, path := range []string{
		"/v1/HOP2/netherlands-socks/HOP1/" + source,
		"/v1/HOP1/" + source + "/HOP2/netherlands-socks",
		"/v1/select=EU*/HOP2/netherlands-socks/HOP1/" + source,
		"/v1/select=EU%2FWest/HOP1/" + source + "/HOP2/netherlands-socks",
		"/v1/deselect=EU*/HOP2/netherlands-socks/HOP1/" + source,
		"/v1/HOP2/netherlands-socks/HOP1/" + strings.TrimPrefix(source, "https://"),
	} {
		t.Run(path, func(t *testing.T) {
			node, u, err := ParseSource(path)
			if err != nil || node != "netherlands-socks" || u.String() != source {
				t.Fatalf("v1 route did not preserve source: %v", err)
			}
		})
	}
	// Percent-escaped markers are source data, not outer delimiters.
	source = "https://provider.example/%2FHOP2%2F/%252FHOP1%252F?q=%2FHOP3%2F"
	_, u, err := ParseSource("/v1/HOP2/netherlands/HOP1/" + source)
	if err != nil || u.String() != source {
		t.Fatal("decoded source before splitting hop markers")
	}
}

func TestV1SocksURLAndAppendTitle(t *testing.T) {
	const proxy = "socks://user:p%40ss@203.0.113.20:1080"
	for _, tc := range []struct {
		prefix, suffix, wantName string
	}{
		{"", "", "Example + SOCKS · YouTube/Telegram paid"},
		{"append-title=My+Exit%20%2F%20Paid/", "My+Exit / Paid", "Example + My+Exit / Paid"},
		{"append-title=/", "", "Example"},
	} {
		for _, hops := range []string{"HOP2/" + proxy + "/HOP1/" + sourceURL, "HOP1/" + sourceURL + "/HOP2/" + proxy} {
			h := New(nil)
			h.fetch = fetchFunc(func(_ context.Context, u *url.URL, _ http.Header) (fetched, error) {
				if u.String() != sourceURL {
					t.Fatal("source URL changed")
				}
				return fetched{Body: []byte(vless), Header: http.Header{"Profile-Title": {"Original"}}}, nil
			})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/"+tc.prefix+hops, nil))
			if w.Code != 200 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			var configs []chain.Object
			if err := json.Unmarshal(w.Body.Bytes(), &configs); err != nil || len(configs) != 1 || configs[0]["remarks"] != tc.wantName {
				t.Fatalf("wrong remarks: %v", configs)
			}
			title, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(w.Header().Get("Profile-Title"), "base64:"))
			wantTitle := "Original"
			if tc.prefix == "" {
				wantTitle += " + SOCKS · YouTube/Telegram paid"
			} else if tc.suffix != "" {
				wantTitle += " + " + tc.suffix
			}
			if err != nil || string(title) != wantTitle {
				t.Fatalf("wrong title: %s %v", title, err)
			}
			var found bool
			for _, raw := range configs[0]["outbounds"].([]any) {
				out := raw.(map[string]any)
				if out["protocol"] != "socks" {
					continue
				}
				server := out["settings"].(map[string]any)["servers"].([]any)[0].(map[string]any)
				user := server["users"].([]any)[0].(map[string]any)
				if server["address"] != "203.0.113.20" || server["port"] != float64(1080) || user["user"] != "user" || user["pass"] != "p@ss" {
					t.Fatal("SOCKS URL changed in output")
				}
				found = true
			}
			if !found || strings.Contains(w.Header().Get("Content-Disposition"), "user") {
				t.Fatal("missing SOCKS outbound or credential in filename")
			}
		}
	}
}

func TestV1SocksURLDiagnosticsAndNoAuth(t *testing.T) {
	for _, raw := range []string{"socks://proxy.example:1080", "socks://[2001:db8::1]:1080"} {
		route, err := parseRoute("/v1/HOP2/" + raw + "/HOP1/" + sourceURL)
		if err != nil || route.inlineExit == nil {
			t.Fatal("rejected a valid unauthenticated SOCKS URL")
		}
	}
	var logs bytes.Buffer
	h := NewWithLogger(nil, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		return fetched{Body: []byte(vless)}, nil
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/HOP2/socks://secret-user:secret-pass@proxy.example:1080/HOP1/"+sourceURL, nil))
	if w.Code != 200 {
		t.Fatal("direct SOCKS URL requires a configured exit")
	}
	if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "proxy.example") || strings.Contains(w.Header().Get("Profile-Title"), "secret") {
		t.Fatal("SOCKS URL leaked into diagnostics or title")
	}
}

func TestV1AppendTitleConfiguredExit(t *testing.T) {
	h := New(testExits())
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		return fetched{Body: []byte(vless), Header: http.Header{"Profile-Title": {"Original"}}}, nil
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/append-title=Custom/HOP2/netherlands/HOP1/"+sourceURL, nil))
	var configs []chain.Object
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &configs) != nil || len(configs) != 1 || configs[0]["remarks"] != "Example + Custom" {
		t.Fatal("custom title did not apply to a configured exit")
	}
	title, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(w.Header().Get("Profile-Title"), "base64:"))
	if err != nil || string(title) != "Original + Custom" {
		t.Fatal("custom subscription title was not applied")
	}
}

func TestV1RejectsInvalidRoutesBeforeFetch(t *testing.T) {
	valid := "/v1/HOP2/netherlands/HOP1/" + sourceURL
	paths := []string{
		"/v1/", "/v1/HOP1/" + sourceURL, "/v1/HOP2/netherlands",
		"/v1/HOP2//HOP1/" + sourceURL,
		"/v1/HOP1//HOP2/netherlands",
		"/v1/HOP1/HOP1/private/HOP2/netherlands",
		"/v1/HOP1/HOP2/private/HOP2/netherlands",
		"/v1/HOP2/netherlands/HOP2/netherlands/HOP1/" + sourceURL,
		valid + "/HOP1/" + sourceURL,
		valid + "/HOP3/unsupported",
		"/v1/HOP3/unsupported/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=*/select=EU*/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=*/deselect=EU*/select=EU*/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=EU*/select=*/deselect=US*/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=*/deselect=EU*/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=%00/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=%FF/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/deselect=" + strings.Repeat("x", 1025) + "/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/unknown=value/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=*/HOP2/netherlands/select=EU/HOP1/" + sourceURL,
		"/v1//HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=%00/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=%FF/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=" + strings.Repeat("x", 1025) + "/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/HOP2/%6Eetherlands/HOP1/" + sourceURL,
		"/v1/HOP2/not-configured/HOP1/" + sourceURL,
		"/v1/HOP2/../HOP1/" + sourceURL,
		"/v1/HOP2/netherlands/HOP1/http://provider.example/private",
		"/v1/HOP2/netherlands/HOP1/https://user:SECRET@provider.example/private",
		"/v1/HOP2/netherlands/HOP1/https://provider.example/private#SECRET",
		"/v1/select=%ZZ/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/" + strings.Repeat("x", 16384),
		"/v1/socksinbound=/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/socksinbound=0/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/socksinbound=65536/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/httpinbound=-1/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/httpinbound=10808x/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/httpinbound=%31%30%38%30%38/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/socksinbound=99999999999999999999/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/socksinbound=21080/HOP2/netherlands/socksinbound=21081/HOP1/" + sourceURL,
		"/v1/socksinbound=+21080/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/socksinbound=21080/socksinbound=21081/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/HOP2/netherlands/socksinbound=21080/HOP1/" + sourceURL,
		"/v1/append-title=one/append-title=two/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/append-title=%00/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/append-title=%FF/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/append-title=" + strings.Repeat("x", 257) + "/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user@host.example:1080/HOP1/" + sourceURL,
		"/v1/HOP2/socks://%FF:secret@host.example:1080/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example:0/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example:65536/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example:1080/path/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example:1080?x=1/HOP1/" + sourceURL,
		"/v1/HOP2/socks://%00:secret@host.example:1080/HOP1/" + sourceURL,
		"/v1/HOP2/socks://user:secret@host.example:1080/HOP3/extra/HOP1/" + sourceURL,
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			h := New(nil)
			h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
				t.Fatal("fetched an invalid request")
				return fetched{}, nil
			})
			w := httptest.NewRecorder()
			// Invalid escapes can never be parsed by httptest.NewRequest; feed
			// the raw target directly to exercise defensive handler validation.
			r := httptest.NewRequest("GET", "/", nil)
			r.RequestURI = path
			h.ServeHTTP(w, r)
			if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "not found" {
				t.Fatalf("invalid route disclosed details: status=%d", w.Code)
			}
		})
	}
}

func TestV1SelectionOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		filter, pattern string
		names           []string
		status          int
	}{
		{"", "", []string{"EU West", "EU East", "USA", "EU+Special", "EU/West", "Нидерланды"}, 200},
		{"select", "EU*", []string{"EU West", "EU East", "EU+Special", "EU/West"}, 200},
		{"select", "EU West", []string{"EU West"}, 200},
		{"select", "EU+Special", []string{"EU+Special"}, 200},
		{"select", "EU/West", []string{"EU/West"}, 200},
		{"select", "Нидерланды", []string{"Нидерланды"}, 200},
		{"select", "eu*", nil, 422},
		{"select", "NO-MATCH-SECRET", nil, 422},
		{"deselect", "EU*", []string{"USA", "Нидерланды"}, 200},
		{"deselect", "EU West", []string{"EU East", "USA", "EU+Special", "EU/West", "Нидерланды"}, 200},
		{"deselect", "EU+Special", []string{"EU West", "EU East", "USA", "EU/West", "Нидерланды"}, 200},
		{"deselect", "EU/West", []string{"EU West", "EU East", "USA", "EU+Special", "Нидерланды"}, 200},
		{"deselect", "Нидерланды", []string{"EU West", "EU East", "USA", "EU+Special", "EU/West"}, 200},
		{"deselect", "eu*", []string{"EU West", "EU East", "USA", "EU+Special", "EU/West", "Нидерланды"}, 200},
		{"deselect", "*", nil, 422},
	} {
		t.Run(tc.filter+"/"+tc.pattern, func(t *testing.T) {
			exits := testExits()
			exits["personal-test"] = exits["netherlands"]
			h := New(exits)
			fetches := 0
			h.fetch = fetchFunc(func(_ context.Context, u *url.URL, headers http.Header) (fetched, error) {
				fetches++
				if u.String() != sourceURL || headers.Get("X-Hwid") != "GENUINE-DEVICE" {
					t.Fatal("changed source URL or device header")
				}
				var links []string
				for _, name := range []string{"EU West", "EU East", "USA", "EU+Special", "EU/West", "Нидерланды"} {
					links = append(links, strings.TrimSuffix(vless, "#Example")+"#"+url.PathEscape(name))
				}
				return fetched{Body: []byte(strings.Join(links, "\n")), Header: http.Header{}}, nil
			})
			srv := httptest.NewServer(h)
			defer srv.Close()
			for _, hops := range []string{
				"HOP2/personal-test/HOP1/" + sourceURL,
				"HOP1/" + sourceURL + "/HOP2/personal-test",
			} {
				prefix := "/v1/"
				if tc.filter != "" {
					prefix += tc.filter + "=" + url.PathEscape(tc.pattern) + "/"
				}
				req, _ := http.NewRequest("GET", srv.URL+prefix+hops, nil)
				req.Header.Set("X-Hwid", "GENUINE-DEVICE")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				var configs []chain.Object
				err = json.NewDecoder(resp.Body).Decode(&configs)
				resp.Body.Close()
				if resp.StatusCode != tc.status {
					t.Fatalf("status=%d want=%d", resp.StatusCode, tc.status)
				}
				if tc.status != 200 {
					if resp.Header.Get("X-Double-Connections") != "" {
						t.Fatal("partial selection published")
					}
					continue
				}
				if err != nil || len(configs) != len(tc.names) || resp.Header.Get("X-Double-Connections") != jsonNumber(len(tc.names)) {
					t.Fatal("wrong selected connection count")
				}
				for i, c := range configs {
					if !strings.HasPrefix(c["remarks"].(string), tc.names[i]+" + ") {
						t.Fatal("selection changed original order or name")
					}
				}
			}
			if fetches != 2 {
				t.Fatal("unexpected upstream fetch count")
			}
		})
	}
}

func TestV1PrivateSourceStillRejected(t *testing.T) {
	h := New(testExits())
	h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
		t.Fatal("fetched private source")
		return fetched{}, nil
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/HOP2/netherlands/HOP1/https://127.0.0.1/private", nil))
	if w.Code != 502 || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Fatal("lost source safety or error privacy")
	}
}

func TestV1HeadAndStaticSelectionError(t *testing.T) {
	for _, tc := range []struct {
		method, prefix string
		status         int
	}{{"HEAD", "/v1/", 200}, {"HEAD", "/v1/deselect=Other/", 200},
		{"GET", "/v1/select=PRIVATE-NO-MATCH/", 422}, {"GET", "/v1/deselect=*/", 422}} {
		h := New(testExits())
		h.fetch = fetchFunc(func(context.Context, *url.URL, http.Header) (fetched, error) {
			return fetched{Body: []byte(vless), Header: http.Header{}}, nil
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.prefix+"HOP2/netherlands/HOP1/"+sourceURL, nil))
		if w.Code != tc.status || strings.Contains(w.Body.String(), "PRIVATE-NO-MATCH") {
			t.Fatal("wrong status or selection leaked in error")
		}
		if tc.method == "HEAD" && (w.Body.Len() != 0 || w.Header().Get("X-Double-Connections") != "1") {
			t.Fatal("HEAD published a body or lost metadata")
		}
	}
}

func FuzzV1RouteParsing(f *testing.F) {
	for _, seed := range []string{
		"/v1/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/select=*/HOP1/" + sourceURL + "/HOP2/netherlands",
		"/v1/deselect=EU*/HOP1/" + sourceURL + "/HOP2/netherlands",
		"/v1/select=*/deselect=EU*/HOP2/netherlands/HOP1/" + sourceURL,
		"/v1/HOP1/HOP1/x/HOP2/netherlands",
		"/v1/select=%FF/HOP2/netherlands/HOP1/" + sourceURL,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		route, err := parseRoute(raw)
		if err == nil && (route.source == nil || route.source.Scheme != "https" || route.node == "") {
			t.Fatal("accepted incomplete route")
		}
	})
}
