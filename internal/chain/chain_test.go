package chain

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

const testURI = "vless://00000000-0000-4000-8000-000000000001@203.0.113.10:443?security=tls&type=tcp&sni=relay.example#Example"

func testProxy(tag string) Object {
	return Object{"tag": tag, "protocol": "vless", "settings": Object{"vnext": []any{Object{
		"address": "203.0.113.10", "port": 443, "users": []any{Object{"id": "00000000-0000-4000-8000-000000000001", "encryption": "none"}}}}},
		"streamSettings": Object{"network": "tcp", "security": "tls", "tlsSettings": Object{"serverName": "relay.example"}}}
}

func testExit() Exit { return Exit{Outbound: testProxy("exit"), Name: "Netherlands REALITY"} }

func testConnection(balanced bool) Object {
	c := Object{"remarks": "Synthetic", "dns": Object{"servers": []any{"fakedns", "1.1.1.1"}},
		"fakedns":   []any{Object{"ipPool": "198.18.0.0/15", "poolSize": 1024}},
		"inbounds":  []any{Object{"tag": "socks", "protocol": "socks", "port": 10808}},
		"outbounds": []any{testProxy("proxy"), testProxy("proxy-2"), Object{"tag": "direct", "protocol": "freedom"}, Object{"tag": "block", "protocol": "blackhole"}},
		"routing": Object{"domainStrategy": "AsIs", "rules": []any{
			Object{"type": "field", "domain": []string{"full:direct.telegram.org"}, "outboundTag": "direct"},
			Object{"type": "field", "domain": []string{"full:blocked.youtube.com"}, "outboundTag": "block"},
			Object{"type": "field", "ip": []string{"91.108.4.1/32"}, "outboundTag": "direct"},
			Object{"type": "field", "domain": []string{"full:forced.example"}, "outboundTag": "proxy-2"},
			Object{"type": "field", "network": "tcp,udp", "balancerTag": "paid"}}}}
	if balanced {
		object(c["routing"])["balancers"] = []any{Object{"tag": "paid", "selector": []string{"proxy"}, "fallbackTag": "proxy", "strategy": Object{"type": "leastPing"}}}
		c["burstObservatory"] = Object{"subjectSelector": []string{"proxy"}, "pingConfig": Object{"destination": "https://probe.example", "interval": "12h"}}
	} else {
		rules, _ := objects(object(c["routing"])["rules"])
		delete(rules[len(rules)-1], "balancerTag")
		rules[len(rules)-1]["outboundTag"] = "proxy"
	}
	return c
}

// Evaluate the actual generated classification rules through loopback stages.
// DNS and geodata resolution belong to Xray and are tested using its validator.
func testRoute(t *testing.T, config Object, domain, ip string, port string, networks ...string) string {
	t.Helper()
	c := clone(config)
	rules, _ := objects(object(c["routing"])["rules"])
	outbounds, _ := objects(c["outbounds"])
	byTag := map[string]Object{}
	for _, out := range outbounds {
		byTag[text(out["tag"])] = out
	}
	inbound := "socks"
	network := "tcp"
	if len(networks) > 0 {
		network = networks[0]
	}
	if len(networks) > 1 {
		inbound = networks[1]
	}
	for depth := 0; depth < 20; depth++ {
		selected := ""
		for _, r := range rules {
			if allowed := text(r["network"]); allowed != "" && !contains(strings.Split(allowed, ","), network) {
				continue
			}
			if tags, _ := stringsOf(r["inboundTag"]); len(tags) > 0 && !contains(tags, inbound) {
				continue
			}
			if r["port"] != nil && text(r["port"]) != port {
				continue
			}
			if networks, _ := stringsOf(r["ip"]); len(networks) > 0 {
				addr, e := netip.ParseAddr(ip)
				matched := false
				if e == nil {
					for _, network := range networks {
						p, e := netip.ParsePrefix(network)
						if e != nil {
							a, e := netip.ParseAddr(network)
							if e == nil {
								p = netip.PrefixFrom(a, a.BitLen())
							}
						}
						matched = matched || p.Contains(addr)
					}
				}
				if !matched {
					continue
				}
			}
			if patterns, _ := stringsOf(r["domain"]); len(patterns) > 0 {
				matched := false
				for _, p := range patterns {
					kind, value, _ := strings.Cut(p, ":")
					matched = matched || (kind == "domain" && (domain == value || strings.HasSuffix(domain, "."+value))) || (kind == "full" && domain == value)
				}
				if !matched {
					continue
				}
			}
			if bal := text(r["balancerTag"]); bal != "" {
				return "balancer:" + bal
			}
			selected = text(r["outboundTag"])
			break
		}
		if selected == "" {
			selected = text(outbounds[0]["tag"])
		}
		out := byTag[selected]
		if text(out["protocol"]) != "loopback" {
			if strings.Contains(selected, "double_exit_") {
				return "netherlands"
			}
			if text(out["protocol"]) == "dns" {
				return "local-dns"
			}
			return selected
		}
		inbound = text(object(out["settings"])["inboundTag"])
	}
	t.Fatal("routing recursion")
	return ""
}

func contains(values []string, s string) bool {
	for _, v := range values {
		if v == s {
			return true
		}
	}
	return false
}

func TestComposeRoutes(t *testing.T) {
	for _, balanced := range []bool{true, false} {
		t.Run(map[bool]string{true: "balanced", false: "single"}[balanced], func(t *testing.T) {
			source, exit := testConnection(balanced), testExit()
			before, exitBefore := clone(source), clone(exit.Outbound)
			c, err := Compose(source, exit)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(clone(source), before) || !reflect.DeepEqual(clone(exit.Outbound), exitBefore) {
				t.Fatal("mutated inputs")
			}
			paid := "proxy"
			if balanced {
				paid = "balancer:paid"
			}
			for _, tc := range []struct{ domain, ip, port, want string }{
				{"www.youtube.com", "", "443", paid}, {"r1.googlevideo.com", "", "443", paid},
				{"api.telegram.org", "", "443", paid}, {"t.me", "", "80", paid},
				{"", "149.154.167.50", "5222", paid}, {"", "2001:b28:f23d::1", "443", paid},
				{"", "91.108.4.1", "443", "direct"}, {"direct.telegram.org", "", "443", "direct"},
				{"blocked.youtube.com", "", "443", "block"}, {"forced.example", "", "443", "netherlands"},
				{"example.com", "", "443", "netherlands"}, {"nottelegram.org", "", "443", "netherlands"},
				{"", "149.154.176.1", "443", "netherlands"}, {"", "240.1.1.1", "53", "local-dns"},
			} {
				if got := testRoute(t, c, tc.domain, tc.ip, tc.port); got != tc.want {
					t.Errorf("%+v got %q", tc, got)
				}
			}
			cc := clone(c)
			for _, key := range []string{"dns", "fakedns", "inbounds", "burstObservatory"} {
				if !reflect.DeepEqual(cc[key], before[key]) {
					t.Errorf("changed %s", key)
				}
			}
			if !reflect.DeepEqual(object(cc["routing"])["balancers"], object(before["routing"])["balancers"]) {
				t.Fatal("changed balancers")
			}
			orig, _ := objects(before["outbounds"])
			outs, _ := objects(cc["outbounds"])
			if !reflect.DeepEqual(outs[:len(orig)], orig) {
				t.Fatal("changed outbound order/settings")
			}
			for _, out := range outs[len(orig):] {
				if strings.HasPrefix(text(out["tag"]), "proxy") {
					t.Fatal("generated outbound included in provider selector")
				}
			}
		})
	}
}

func TestFallbacksAndSeparatePaidTargets(t *testing.T) {
	source := testConnection(true)
	balancers, _ := objects(object(source["routing"])["balancers"])
	delete(balancers[0], "fallbackTag")
	c, err := Compose(source, testExit())
	if err != nil {
		t.Fatal(err)
	}
	outs, _ := objects(c["outbounds"])
	if text(outs[0]["tag"]) != "proxy" {
		t.Fatal("implicit fallback changed")
	}
	dialers := map[string]bool{}
	for _, out := range outs {
		dialers[text(object(object(out["streamSettings"])["sockopt"])["dialerProxy"])] = true
	}
	if !dialers["proxy"] || !dialers["proxy-2"] {
		t.Fatal("original target dialers not preserved")
	}
	if _, err := Compose(c, testExit()); err == nil {
		t.Fatal("accepted recursive transformation")
	}
}

func TestUnsafeRoutingRejected(t *testing.T) {
	for _, change := range []func(Object){
		func(c Object) { object(c["routing"])["script"] = "private-script" },
		func(c Object) { bs, _ := objects(object(c["routing"])["balancers"]); bs[0]["selector"] = []any{""} },
		func(c Object) { bs, _ := objects(object(c["routing"])["balancers"]); bs[0]["fallbackTag"] = "direct" },
		func(c Object) {
			bs, _ := objects(object(c["routing"])["balancers"])
			bs[0]["selector"] = []any{"proxy", "direct"}
		},
		func(c Object) { rs, _ := objects(object(c["routing"])["rules"]); rs[0]["balancerTag"] = "paid" },
	} {
		c := clone(testConnection(true))
		change(c)
		if _, err := Compose(c, testExit()); err == nil {
			t.Fatal("accepted unsafe routing")
		}
	}
}

func TestParseAndTransformEveryConnection(t *testing.T) {
	array, _ := json.Marshal([]Object{testConnection(true), testConnection(false)})
	for _, input := range [][]byte{[]byte(testURI + "\n" + testURI), []byte(base64.StdEncoding.EncodeToString([]byte(testURI + "\n" + testURI))), array} {
		out, count, err := Transform(input, testExit(), false)
		if err != nil || count != 2 {
			t.Fatalf("count=%d err=%v", count, err)
		}
		var configs []Object
		if json.Unmarshal(out, &configs) != nil || len(configs) != 2 {
			t.Fatal("not a subscription array")
		}
		for _, c := range configs {
			if testRoute(t, c, "api.telegram.org", "", "443") == "netherlands" {
				t.Fatal("Telegram chained")
			}
			if testRoute(t, c, "example.com", "", "443") != "netherlands" {
				t.Fatal("missing chain")
			}
		}
	}
}

func TestParseErrorsAreAtomicAndSecretFree(t *testing.T) {
	for _, input := range []string{
		testURI + "\ntrojan://PRIVATE-TOKEN@bad.example:443", "{PRIVATE-TOKEN", "[]",
		strings.Replace(testURI, "203.0.113.10", "0.0.0.0", 1),
		strings.Replace(testURI, "#Example", "&unknown=PRIVATE-TOKEN#Example", 1),
		strings.Replace(testURI, "#Example", "&type=ws#Example", 1),
	} {
		out, count, err := Transform([]byte(input), testExit(), false)
		if err == nil || out != nil || count != 0 {
			t.Fatal("partial or accepted invalid subscription")
		}
		if strings.Contains(err.Error(), "PRIVATE-TOKEN") {
			t.Fatal("error leaked credential")
		}
	}
	if _, _, err := Transform([]byte(testURI), testExit(), true); err == nil {
		t.Fatal("discarded separate routing metadata")
	}
}

func TestValidateExit(t *testing.T) {
	for _, v := range []any{testProxy("exit"), Object{"outbounds": []any{testProxy("exit"), Object{"tag": "direct", "protocol": "freedom"}}}} {
		data, _ := json.Marshal(v)
		if _, err := ValidateExit(data); err != nil {
			t.Fatal(err)
		}
	}
	exit := testProxy("exit")
	object(exit["streamSettings"])["sockopt"] = Object{"dialerProxy": "proxy"}
	data, _ := json.Marshal(exit)
	if _, err := ValidateExit(data); err == nil {
		t.Fatal("accepted already chained exit")
	}
}

func TestVLESSTransports(t *testing.T) {
	for _, tc := range []struct{ query, network, settings string }{
		{"type=ws&security=tls&host=front.example&path=%2Fsocket&alpn=h2%2Chttp%2F1.1&fp=chrome&allowInsecure=0", "ws", "wsSettings"},
		{"type=httpupgrade&security=tls&host=front.example&path=%2Fupgrade", "httpupgrade", "httpupgradeSettings"},
		{"type=grpc&security=reality&pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&sni=cover.example&serviceName=rpc&mode=multi&authority=front.example&flow=xtls-rprx-vision", "grpc", "grpcSettings"},
		{"type=xhttp&security=tls&path=%2Fstream&host=front.example&mode=auto", "xhttp", "xhttpSettings"},
		{"type=tcp&security=none&headerType=http&host=front.example&path=%2Findex", "tcp", "tcpSettings"},
		{"type=raw&security=none&packetEncoding=xudp", "raw", ""},
	} {
		uri := strings.Split(testURI, "?")[0] + "?" + tc.query + "#%F0%9F%87%B3%F0%9F%87%B1%20Example"
		c, err := parseVLESS(uri)
		if err != nil {
			t.Fatalf("%s: %v", tc.network, err)
		}
		outs, _ := objects(c["outbounds"])
		stream := object(outs[0]["streamSettings"])
		if text(stream["network"]) != tc.network || (tc.settings != "" && object(stream[tc.settings]) == nil) {
			t.Fatalf("lost %s settings", tc.network)
		}
		if text(c["remarks"]) != "🇳🇱 Example" {
			t.Fatal("lost Unicode name")
		}
	}
}

func TestOriginalRuleConditionsAndSelectors(t *testing.T) {
	c := clone(testConnection(true))
	rules, _ := objects(object(c["routing"])["rules"])
	rules[3]["user"] = []any{"owner"}
	rules[3]["port"] = "443"
	rules[3]["inboundTag"] = []any{"socks"}
	rules[3]["ruleTag"] = "provider-rule"
	bs, _ := objects(object(c["routing"])["balancers"])
	object(c["routing"])["balancers"] = append(list(bs), Object{"tag": "other", "selector": []any{"_"}})
	before := clone(c)
	out, err := Compose(c, testExit())
	if err != nil {
		t.Fatal(err)
	}
	afterRules, _ := objects(object(out["routing"])["rules"])
	var originalRules []Object
	for _, r := range afterRules {
		if !strings.Contains(text(r["ruleTag"]), "double_") {
			originalRules = append(originalRules, clone(r))
		}
	}
	beforeRules, _ := objects(object(before["routing"])["rules"])
	if len(originalRules) != len(beforeRules) {
		t.Fatal("lost source rules")
	}
	for i, r := range beforeRules {
		r = clone(r)
		delete(r, "outboundTag")
		delete(r, "balancerTag")
		a := originalRules[i]
		delete(a, "outboundTag")
		delete(a, "balancerTag")
		if !reflect.DeepEqual(a, r) {
			t.Fatal("original rule conditions/order changed")
		}
	}
	outs, _ := objects(out["outbounds"])
	for _, o := range outs[len(before["outbounds"].([]any)):] {
		if strings.HasPrefix(text(o["tag"]), "_") {
			t.Fatal("generated tag matches provider selector")
		}
	}
}

func TestSubscriptionSizeAndSingleJSON(t *testing.T) {
	data, _ := json.Marshal(testConnection(true))
	output, count, err := Transform(data, testExit(), false)
	if err != nil || count != 1 || output[0] != '[' {
		t.Fatal("single JSON did not become an array")
	}
	if _, _, err := Transform([]byte(strings.Repeat(testURI+"\n", MaxConnections+1)), testExit(), false); err == nil {
		t.Fatal("accepted too many connections")
	}
}

func TestSOCKSExitAndTCPDNS(t *testing.T) {
	source := testConnection(true)
	object(source["dns"])["servers"] = []any{
		"fakedns", "1.1.1.2", "8.8.8.8:5353", "2606:4700:4700::1111",
		Object{"address": "1.0.0.2", "port": 5353, "domains": []string{"domain:example.com"}, "skipFallback": true},
		"https://1.1.1.1/dns-query", "tcp://8.8.4.4", "localhost",
	}
	before := clone(source)
	for _, name := range []string{"Netherlands SOCKS (TCP)", "Netherlands Timeweb SOCKS (TCP)"} {
		exit := Exit{Name: name, TCPOnly: true, Outbound: Object{"tag": "exit", "protocol": "socks", "settings": Object{"servers": []any{Object{
			"address": "203.0.113.20", "port": 5432, "users": []any{Object{"user": "synthetic", "pass": "synthetic"}},
		}}}}}
		data, _ := json.Marshal(exit.Outbound)
		if _, err := ValidateExit(data); err != nil {
			t.Fatal(err)
		}
		c, err := Compose(source, exit)
		if err != nil {
			t.Fatal(err)
		}
		servers := object(c["dns"])["servers"].([]any)
		want := []string{"fakedns", "tcp://1.1.1.2", "tcp://8.8.8.8:5353", "tcp://[2606:4700:4700::1111]"}
		for i, expected := range want {
			if servers[i] != expected {
				t.Fatalf("resolver %d = %v", i, servers[i])
			}
		}
		custom := object(servers[4])
		if custom["address"] != "tcp://1.0.0.2:5353" || custom["skipFallback"] != true || len(custom["domains"].([]any)) != 1 {
			t.Fatal("lost resolver identity or conditions")
		}
		if servers[5] != "https://1.1.1.1/dns-query" || servers[6] != "tcp://8.8.4.4" || servers[7] != "localhost" {
			t.Fatal("changed non-UDP DNS")
		}
		if !reflect.DeepEqual(clone(source), before) {
			t.Fatal("mutated original DNS")
		}
		if testRoute(t, c, "api.telegram.org", "", "443") != "balancer:paid" || testRoute(t, c, "www.youtube.com", "", "443") != "balancer:paid" {
			t.Fatal("lost paid application exceptions")
		}
		if testRoute(t, c, "", "1.1.1.1", "53", "udp") != "local-dns" {
			t.Fatal("UDP DNS was sent to TCP-only SOCKS")
		}
		if testRoute(t, c, "", "1.1.1.1", "53", "tcp") != "netherlands" {
			t.Fatal("TCP DNS did not use exit")
		}
		if !strings.Contains(text(c["remarks"]), " + "+name) {
			t.Fatal("wrong exit in connection name")
		}
		outs, _ := objects(c["outbounds"])
		for _, out := range outs {
			if strings.Contains(text(out["tag"]), "double_exit_") && text(out["protocol"]) != "socks" {
				t.Fatal("wrong second-hop protocol")
			}
		}
	}
}

func TestInvalidSOCKSExitRejected(t *testing.T) {
	for _, settings := range []Object{{}, {"servers": []any{}}, {"servers": []any{Object{"address": "relay.example", "port": 0}}}, {"servers": []any{Object{"address": "relay.example", "port": 1.5}}}} {
		data, _ := json.Marshal(Object{"tag": "exit", "protocol": "socks", "settings": settings})
		if _, err := ValidateExit(data); err == nil {
			t.Fatal("accepted invalid SOCKS exit")
		}
	}
}

func TestInternalDNSReentersInboundScopedPaidPolicy(t *testing.T) {
	source := clone(testConnection(true))
	source["dns"] = Object{"servers": []any{"8.8.8.8", "1.1.1.1"}, "queryStrategy": "UseIP"}
	rules, _ := objects(object(source["routing"])["rules"])
	rules[len(rules)-1]["inboundTag"] = []any{"socks", "http"}
	// DNS from the application must retain an earlier explicit bypass too.
	object(source["routing"])["rules"] = append([]any{Object{"type": "field", "inboundTag": []any{"socks"}, "ip": []any{"8.8.8.8/32"}, "outboundTag": "direct"}}, list(rules)...)
	before := clone(source)
	result, err := Compose(source, testExit())
	if err != nil {
		t.Fatal(err)
	}
	dnsTag := text(object(result["dns"])["tag"])
	if dnsTag == "" {
		t.Fatal("internal DNS has no route into the provider's inbound-scoped policy; it falls back to the first paid outbound")
	}
	if dnsTag == "socks" || dnsTag == "http" {
		t.Fatal("DNS tag collides with an application inbound and triggers DNS self-loop prevention")
	}
	outbounds, _ := objects(result["outbounds"])
	byTag := map[string]Object{}
	for _, out := range outbounds {
		byTag[text(out["tag"])] = out
	}
	generated, _ := objects(object(result["routing"])["rules"])
	first := clone(generated[0])
	tags, _ := stringsOf(first["inboundTag"])
	if len(tags) != 1 || tags[0] != dnsTag {
		t.Fatal("DNS policy must be routed before rules that may trigger DNS resolution")
	}
	gateway := byTag[text(first["outboundTag"])]
	if text(gateway["protocol"]) != "loopback" || text(object(gateway["settings"])["inboundTag"]) != "socks" {
		t.Fatal("internal DNS does not reenter the original application policy")
	}
	if got := testRoute(t, result, "", "8.8.8.8", "53", "udp", dnsTag); got != "direct" {
		t.Fatalf("DNS bypass lost: %s", got)
	}
	if got := testRoute(t, result, "", "1.1.1.1", "53", "udp", dnsTag); got != "netherlands" {
		t.Fatalf("DNS did not use the normal paid-chain policy: %s", got)
	}
	afterDNS := clone(object(result["dns"]))
	delete(afterDNS, "tag")
	if !reflect.DeepEqual(afterDNS, object(before["dns"])) || !reflect.DeepEqual(clone(source), before) {
		t.Fatal("changed resolver settings or mutated source")
	}
}

func TestExplicitDNSPolicyAndRestrictedInboundRulesArePreserved(t *testing.T) {
	for _, change := range []func(Object){
		func(c Object) { object(c["dns"])["tag"] = "provider-dns" },
		func(c Object) { object(c["dns"])["script"] = "provider-script" },
		func(c Object) {
			object(c["dns"])["servers"] = []any{Object{"address": "8.8.8.8", "tag": "provider-resolver"}}
		},
		func(c Object) { r, _ := objects(object(c["routing"])["rules"]); r[len(r)-1]["port"] = "443" },
		func(c Object) { r, _ := objects(object(c["routing"])["rules"]); r[len(r)-1]["network"] = "tcp" },
		func(c Object) {
			c["outbounds"] = append(c["outbounds"].([]any), Object{"tag": "provider-dns", "protocol": "dns", "settings": Object{}})
			object(c["routing"])["rules"] = append([]any{Object{"type": "field", "inboundTag": []any{"socks"}, "port": "53", "outboundTag": "provider-dns"}}, object(c["routing"])["rules"].([]any)...)
		},
		func(c Object) {
			c["outbounds"] = append(c["outbounds"].([]any), Object{"tag": "provider-dns", "protocol": "dns", "settings": Object{}})
			object(c["routing"])["rules"] = append([]any{Object{"type": "field", "port": "53", "outboundTag": "provider-dns"}}, object(c["routing"])["rules"].([]any)...)
		},
	} {
		source := clone(testConnection(true))
		rules, _ := objects(object(source["routing"])["rules"])
		rules[len(rules)-1]["inboundTag"] = []any{"socks"}
		change(source)
		result, err := Compose(source, testExit())
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(clone(object(result["dns"])), object(source["dns"])) {
			t.Fatal("overrode an explicit DNS policy or guessed from a restricted inbound rule")
		}
	}
}

func FuzzParseNeverPanics(f *testing.F) {
	for _, seed := range []string{testURI, "{}", "[]", "not-base64", "vless://x@[::]:443"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 65536 {
			t.Skip()
		}
		_, _, _ = Parse(data)
	})
}
