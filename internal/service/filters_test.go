package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

func TestCombinedFiltersOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		options string
		status  int
		name    string
	}{
		{"select=EU*/deselect=*West/", 200, "EU East"},
		{"deselect=*West/select=EU*/", 200, "EU East"},
		{"select=EU%20East/deselect=USA/", 200, "EU East"},
		{"select=EU*/deselect=EU*/", 422, ""},
		{"deselect=EU*/select=EU*/", 422, ""},
	} {
		t.Run(tc.options, func(t *testing.T) {
			h := New(testExits())
			h.fetch = fetchFunc(func(_ context.Context, u *url.URL, _ http.Header) (fetched, error) {
				if u.String() != sourceURL {
					t.Fatal("combined filters altered source URL")
				}
				var links []string
				for _, name := range []string{"EU West", "USA", "EU East"} {
					links = append(links, strings.TrimSuffix(vless, "#Example")+"#"+url.PathEscape(name))
				}
				return fetched{Body: []byte(strings.Join(links, "\n")), Header: http.Header{}}, nil
			})
			srv := httptest.NewServer(h)
			defer srv.Close()
			for _, hops := range []string{
				"HOP2/netherlands/HOP1/" + sourceURL,
				"HOP1/" + sourceURL + "/HOP2/netherlands",
			} {
				resp, err := http.Get(srv.URL + "/v1/" + tc.options + hops)
				if err != nil {
					t.Fatal(err)
				}
				var configs []chain.Object
				err = json.NewDecoder(resp.Body).Decode(&configs)
				resp.Body.Close()
				if resp.StatusCode != tc.status {
					t.Fatalf("combined filters status=%d want=%d", resp.StatusCode, tc.status)
				}
				if tc.status == 200 {
					if err != nil || len(configs) != 1 || resp.Header.Get("X-Double-Connections") != "1" ||
						!strings.HasPrefix(configs[0]["remarks"].(string), tc.name+" + ") {
						t.Fatal("incorrect combined filter result")
					}
				} else if resp.Header.Get("X-Double-Connections") != "" {
					t.Fatal("published partial filter result")
				}
			}
		})
	}
}

func TestInboundPortOptionsOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		options string
		ports   map[string]float64
	}{
		{"socksinbound=21080/httpinbound=21081/", map[string]float64{"socks": 21080, "http": 21081}},
		{"httpinbound=21081/socksinbound=21080/", map[string]float64{"socks": 21080, "http": 21081}},
		{"select=*/deselect=none/socksinbound=21080/", map[string]float64{"socks": 21080, "http": 10809}},
		{"", map[string]float64{"socks": 10808, "http": 10809}},
	} {
		t.Run(tc.options, func(t *testing.T) {
			h := New(testExits())
			h.fetch = fetchFunc(func(_ context.Context, u *url.URL, _ http.Header) (fetched, error) {
				if u.String() != sourceURL {
					t.Fatal("inbound options altered the source URL")
				}
				return fetched{Body: []byte(vless), Header: http.Header{}}, nil
			})
			srv := httptest.NewServer(h)
			defer srv.Close()
			for _, hops := range []string{
				"HOP2/netherlands/HOP1/" + sourceURL,
				"HOP1/" + sourceURL + "/HOP2/netherlands",
			} {
				resp, err := http.Get(srv.URL + "/v1/" + tc.options + hops)
				if err != nil {
					t.Fatal(err)
				}
				var configs []chain.Object
				err = json.NewDecoder(resp.Body).Decode(&configs)
				resp.Body.Close()
				if err != nil || resp.StatusCode != 200 || len(configs) != 1 {
					t.Fatalf("status=%d err=%v", resp.StatusCode, err)
				}
				inbounds, ok := configs[0]["inbounds"].([]any)
				if !ok {
					t.Fatal("output has no inbounds")
				}
				got := map[string]any{}
				for _, in := range inbounds {
					inbound := in.(map[string]any)
					got[inbound["protocol"].(string)] = inbound["port"]
				}
				for protocol, want := range tc.ports {
					if got[protocol] != want {
						t.Fatalf("%s port: got %v want %v", protocol, got[protocol], want)
					}
				}
			}
		})
	}
}
