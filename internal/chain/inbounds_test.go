package chain

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func inboundPorts(t *testing.T, config Object) map[string]any {
	t.Helper()
	inbounds, err := objects(config["inbounds"])
	if err != nil {
		t.Fatal("config has no inbounds")
	}
	ports := map[string]any{}
	for _, in := range inbounds {
		ports[text(in["protocol"])] = in["port"]
	}
	return ports
}

func TestInboundPortOverrides(t *testing.T) {
	// A VLESS link generates both socks and http application inbounds.
	c, err := parseVLESS(testURI)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(c)
	for _, tc := range []struct {
		options TransformOptions
		want    map[string]any
	}{
		{TransformOptions{SocksInboundPort: 21080, HTTPInboundPort: 21081}, map[string]any{"socks": float64(21080), "http": float64(21081)}},
		{TransformOptions{SocksInboundPort: 21080}, map[string]any{"socks": float64(21080), "http": float64(10809)}},
		{TransformOptions{HTTPInboundPort: 21081}, map[string]any{"socks": float64(10808), "http": float64(21081)}},
		{TransformOptions{}, map[string]any{"socks": float64(10808), "http": float64(10809)}},
	} {
		out, count, err := TransformWithOptions(data, testExit(), false, tc.options)
		if err != nil || count != 1 {
			t.Fatalf("port override failed: %v", err)
		}
		var configs []Object
		if json.Unmarshal(out, &configs) != nil {
			t.Fatal("invalid output JSON")
		}
		if got := inboundPorts(t, configs[0]); got["socks"] != tc.want["socks"] || got["http"] != tc.want["http"] {
			t.Fatalf("ports not overridden: %v", got)
		}
	}
}

func TestInboundPortOverridePreservesRouting(t *testing.T) {
	c := testConnection(false)
	data, _ := json.Marshal(c)
	out, _, err := TransformWithOptions(data, testExit(), false, TransformOptions{SocksInboundPort: 21080})
	if err != nil {
		t.Fatal(err)
	}
	var configs []Object
	if json.Unmarshal(out, &configs) != nil {
		t.Fatal("invalid output JSON")
	}
	config := configs[0]
	if got := inboundPorts(t, config); got["socks"] != float64(21080) {
		t.Fatalf("port not overridden: %v", got)
	}
	// Generated chaining/routing must not depend on the app listen ports.
	if testRoute(t, config, "direct.telegram.org", "", "443") != "direct" ||
		testRoute(t, config, "blocked.youtube.com", "", "443") != "block" {
		t.Fatal("port override changed routing policy")
	}
	if got := testRoute(t, config, "forced.example", "", "443"); got == "" || got == "direct" || got == "block" {
		t.Fatalf("paid routing broken: %s", got)
	}
}

func TestInboundPortOverrideWithoutMatchingInboundChangesNothing(t *testing.T) {
	// Drop the generated http inbound: the httpinbound option must be a no-op.
	c, err := parseVLESS(testURI)
	if err != nil {
		t.Fatal(err)
	}
	inbounds, _ := objects(c["inbounds"])
	c["inbounds"] = []any{inbounds[0]}
	data, _ := json.Marshal(c)
	out, _, err := TransformWithOptions(data, testExit(), false, TransformOptions{HTTPInboundPort: 21081})
	if err != nil {
		t.Fatal(err)
	}
	var configs []Object
	if json.Unmarshal(out, &configs) != nil {
		t.Fatal("invalid output JSON")
	}
	got := inboundPorts(t, configs[0])
	if _, present := got["http"]; present {
		t.Fatal("created an inbound that did not exist")
	}
	if got["socks"] != float64(10808) {
		t.Fatal("unrelated inbound port changed")
	}
	// Non-socks/http inbounds are never touched.
	c2 := testConnection(false)
	inbounds2, _ := objects(c2["inbounds"])
	inbounds2[0]["protocol"] = "dokodemo-door"
	c2["inbounds"] = list(inbounds2)
	data2, _ := json.Marshal(c2)
	out2, _, err := TransformWithOptions(data2, testExit(), false, TransformOptions{SocksInboundPort: 21080})
	if err != nil {
		t.Fatal(err)
	}
	var configs2 []Object
	if err := json.Unmarshal(out2, &configs2); err != nil {
		t.Fatal(err)
	}
	if got := inboundPorts(t, configs2[0]); got["dokodemo-door"] != float64(10808) {
		t.Fatal("changed a non-matching inbound")
	}
	for _, options := range []TransformOptions{
		{SocksInboundPort: -1}, {SocksInboundPort: 65536}, {HTTPInboundPort: -1}, {HTTPInboundPort: 65536},
	} {
		if err := options.Validate(); err == nil {
			t.Fatal("accepted invalid port override")
		}
	}
}

func TestInboundOverridesChangeOnlyMatchingPorts(t *testing.T) {
	source := testConnection(true)
	source["inbounds"] = []any{
		Object{"tag": "socks-a", "protocol": "socks", "listen": "127.0.0.1", "port": 10808,
			"settings": Object{"auth": "password", "accounts": []any{Object{"user": "synthetic", "pass": "synthetic"}}},
			"sniffing": Object{"enabled": true, "routeOnly": true}},
		Object{"tag": "socks-b", "protocol": "socks", "listen": "::1", "port": 10810},
		Object{"tag": "http-a", "protocol": "http", "listen": "127.0.0.1", "port": 10809},
		Object{"tag": "http-b", "protocol": "http", "listen": "::1", "port": 10811},
		Object{"tag": "dns", "protocol": "dokodemo-door", "listen": "127.0.0.1", "port": 5353},
	}
	// Verify every output entry, including multiple inbounds of each protocol.
	second := clone(source)
	second["remarks"] = "Second"
	data, err := json.Marshal([]Object{source, second})
	if err != nil {
		t.Fatal(err)
	}
	before := append([]byte(nil), data...)
	baseline, _, err := Transform(data, testExit(), false)
	if err != nil {
		t.Fatal(err)
	}
	actual, count, err := TransformWithOptions(data, testExit(), false,
		TransformOptions{SocksInboundPort: 1, HTTPInboundPort: 65535})
	if err != nil || count != 2 {
		t.Fatalf("override failed: %v", err)
	}
	var want, got []Object
	if err := json.Unmarshal(baseline, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(actual, &got); err != nil {
		t.Fatal(err)
	}
	for _, config := range want {
		inbounds, err := objects(config["inbounds"])
		if err != nil {
			t.Fatal(err)
		}
		for i, port := range []float64{1, 1, 65535, 65535, 5353} {
			inbounds[i]["port"] = port
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("override did not update every matching port or changed other fields")
	}
	if !bytes.Equal(data, before) {
		t.Fatal("source input mutated")
	}
}

func TestInboundOverridesNoMatchIsExactNoOp(t *testing.T) {
	for _, kind := range []string{"absent", "empty", "unrelated"} {
		t.Run(kind, func(t *testing.T) {
			source := testConnection(false)
			switch kind {
			case "absent":
				delete(source, "inbounds")
			case "empty":
				source["inbounds"] = []any{}
			case "unrelated":
				source["inbounds"] = []any{Object{"tag": "dns", "protocol": "dokodemo-door", "port": 5353}}
			}
			data, err := json.Marshal(source)
			if err != nil {
				t.Fatal(err)
			}
			baseline, _, err := Transform(data, testExit(), false)
			if err != nil {
				t.Fatal(err)
			}
			actual, _, err := TransformWithOptions(data, testExit(), false,
				TransformOptions{SocksInboundPort: 21080, HTTPInboundPort: 21081})
			if err != nil || !bytes.Equal(actual, baseline) {
				t.Fatalf("no matching inbounds must be an exact no-op: %v", err)
			}
		})
	}
}
