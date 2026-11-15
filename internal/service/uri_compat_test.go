package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

func TestPinnedVLESSAndHysteria2HTTPConversion(t *testing.T) {
	pinned := strings.Replace(vless, "#Example", "&pcs="+strings.Repeat("ab", 32)+"#Pinned", 1)
	hy2 := "hysteria2://synthetic-auth@203.0.113.11:443/?sni=hy.example&alpn=h3&insecure=0#HY2"
	for _, prefix := range []string{"/netherlands/", "/v1/HOP2/netherlands/HOP1/"} {
		h := New(testExits())
		h.fetch = fetchFunc(func(_ context.Context, u *url.URL, headers http.Header) (fetched, error) {
			if u.String() != sourceURL || headers.Get("X-Hwid") != "GENUINE-DEVICE" {
				t.Fatal("source URL or device header changed")
			}
			return fetched{Body: []byte(base64.StdEncoding.EncodeToString([]byte(pinned + "\n" + hy2))), Header: http.Header{}}, nil
		})
		r := httptest.NewRequest("GET", prefix+sourceURL, nil)
		r.Header.Set("User-Agent", "Hiddify/test")
		r.Header.Set("X-Hwid", "GENUINE-DEVICE")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var configs []chain.Object
		if w.Code != 200 || w.Header().Get("X-Double-Connections") != "2" || json.Unmarshal(w.Body.Bytes(), &configs) != nil || len(configs) != 2 {
			t.Fatal("mixed subscription still fails HTTP conversion")
		}
		if !strings.Contains(w.Body.String(), `"pinnedPeerCertSha256":"`+strings.Repeat("ab", 32)+`"`) ||
			!strings.Contains(w.Body.String(), `"protocol":"hysteria"`) {
			t.Fatal("pin or Hysteria2 entry was lost")
		}
		// HTTP conversion success alone does not claim Hiddify import support.
	}
}
