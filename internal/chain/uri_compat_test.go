package chain

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestVLESSCertificatePinPreserved(t *testing.T) {
	pin := strings.Repeat("AB:", 31) + "AB"
	uri := strings.Replace(testURI, "#Example", "&pcs="+url.QueryEscape(pin)+"&vcn=relay.example#Example", 1)
	c, err := parseVLESS(uri)
	if err != nil {
		t.Fatal(err)
	}
	outs, _ := objects(c["outbounds"])
	tls := object(object(outs[0]["streamSettings"])["tlsSettings"])
	if text(tls["pinnedPeerCertSha256"]) != strings.Repeat("ab", 32) || tls["verifyPeerCertByName"] != "relay.example" {
		t.Fatal("certificate pin or verification name was lost")
	}
	for _, query := range []string{
		"pcs=SECRET", "pcs=", "pcs=" + strings.Repeat("ab", 31),
		"pcs=" + strings.Repeat("ab", 32) + "&pcs=" + strings.Repeat("cd", 32),
	} {
		_, err := parseVLESS(strings.Replace(testURI, "#Example", "&"+query+"#Example", 1))
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("accepted malformed pin or leaked its value")
		}
	}
}

func TestHysteria2URIAndMixedSubscription(t *testing.T) {
	hy2 := "hysteria2://user%3Apass%2Bword@203.0.113.11:443/?sni=hy.example&alpn=h3&insecure=0#HY%20Example"
	for _, input := range []string{hy2, strings.Replace(hy2, "hysteria2://", "hy2://", 1)} {
		configs, full, err := Parse([]byte(input))
		if err != nil || full || len(configs) != 1 {
			t.Fatalf("Hysteria2 parsing failed: %v", err)
		}
		outs, _ := objects(configs[0]["outbounds"])
		out := outs[0]
		stream := object(out["streamSettings"])
		if out["protocol"] != "hysteria" || object(out["settings"])["version"] != 2 ||
			stream["network"] != "hysteria" || stream["security"] != "tls" ||
			object(stream["hysteriaSettings"])["auth"] != "user:pass+word" ||
			object(stream["tlsSettings"])["serverName"] != "hy.example" {
			t.Fatal("Hysteria2 transport, auth or TLS changed")
		}
	}
	pinned := strings.Replace(testURI, "#Example", "&pcs="+strings.Repeat("ab", 32)+"#Example", 1)
	data := []byte(base64.StdEncoding.EncodeToString([]byte(pinned + "\n" + hy2)))
	out, count, err := Transform(data, testExit(), false)
	if err != nil || count != 2 {
		t.Fatalf("mixed pinned VLESS/Hysteria2 subscription failed: %v", err)
	}
	var configs []Object
	if json.Unmarshal(out, &configs) != nil {
		t.Fatal("invalid mixed output")
	}
	for _, c := range configs {
		if testRoute(t, c, "youtube.com", "", "443") != "proxy" ||
			testRoute(t, c, "www.example.com", "", "443") != "netherlands" {
			t.Fatal("mixed subscription route split changed")
		}
	}
}

func TestHysteria2RejectsUnsupportedOptionsAtomically(t *testing.T) {
	base := "hy2://SECRET@203.0.113.11:443/?sni=hy.example"
	for _, input := range []string{
		base + "&obfs=unsupported", base + "&mport=443-445", base + "&sni=duplicate",
		base + "&insecure=invalid", base + "&pcs=invalid",
		base + "&pcs=" + strings.Repeat("ab", 32) + "&pinSHA256=" + strings.Repeat("cd", 32),
		"hy2://203.0.113.11:443/", "hy2://SECRET@203.0.113.11:0/",
	} {
		output, count, err := Transform([]byte(testURI+"\n"+input), testExit(), false)
		if err == nil || output != nil || count != 0 || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("unsupported Hysteria2 settings were dropped, partially accepted or leaked")
		}
	}
}

func TestTLSPinsDoNotDisableVerificationOrApplyToREALITY(t *testing.T) {
	pin := strings.Repeat("AB", 32)
	link := strings.Replace(testURI, "#Example", "&allowInsecure=1&pcs="+pin+","+pin+"#Example", 1)
	c, err := parseVLESS(link)
	if err != nil {
		t.Fatal(err)
	}
	outs, _ := objects(c["outbounds"])
	tls := object(object(outs[0]["streamSettings"])["tlsSettings"])
	if tls["allowInsecure"] == true || tls["pinnedPeerCertSha256"] != strings.ToLower(pin+","+pin) {
		t.Fatal("pin verification weakened or multiple pins dropped")
	}
	if _, err := parseVLESS(strings.Replace(link, "security=tls", "security=reality", 1)); err == nil {
		t.Fatal("TLS pin silently ignored on a REALITY link")
	}
}
