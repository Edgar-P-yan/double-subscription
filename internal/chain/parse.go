package chain

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const MaxConnections = 512

func decodeBase64(s string) ([]byte, error) {
	s = strings.Join(strings.Fields(s), "")
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if value, err := encoding.DecodeString(s); err == nil {
			return value, nil
		}
	}
	return nil, errors.New("invalid base64 subscription")
}

// Parse accepts full Xray JSON (one object or an array), or plain/base64 proxy
// links. It never partially accepts a subscription or silently drops settings.
func Parse(data []byte) ([]Object, bool, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return nil, false, errors.New("upstream subscription is empty")
	}
	if data[0] == '{' || data[0] == '[' {
		var value any
		if json.Unmarshal(data, &value) != nil {
			return nil, false, errors.New("invalid subscription JSON")
		}
		var configs []Object
		var err error
		if config, ok := value.(map[string]any); ok {
			configs = []Object{config}
		} else {
			configs, err = objects(value)
		}
		if err != nil || len(configs) == 0 || len(configs) > MaxConnections {
			return nil, false, errors.New("invalid subscription connection count")
		}
		for _, c := range configs {
			if _, err := objects(c["outbounds"]); err != nil {
				return nil, false, errors.New("expected full Xray configurations")
			}
		}
		return configs, true, nil
	}
	content := string(data)
	if !strings.Contains(content, "://") {
		decoded, err := decodeBase64(content)
		if err != nil {
			return nil, false, err
		}
		content = string(decoded)
	}
	configs := []Object{}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(configs) >= MaxConnections {
			return nil, false, errors.New("too many upstream connections")
		}
		var c Object
		var err error
		if strings.HasPrefix(line, "hysteria2://") || strings.HasPrefix(line, "hy2://") {
			c, err = parseHysteria2(line)
		} else {
			c, err = parseVLESS(line)
		}
		if err != nil {
			return nil, false, err
		}
		configs = append(configs, c)
	}
	if len(configs) == 0 {
		return nil, false, errors.New("upstream subscription has no connections")
	}
	return configs, false, nil
}

func parseVLESS(uri string) (Object, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "vless" || u.User == nil || u.User.Username() == "" || u.Hostname() == "" {
		return nil, errors.New("unsupported link; full Xray JSON, VLESS or Hysteria2 links are required")
	}
	if _, ok := u.User.Password(); ok {
		return nil, errors.New("unexpected VLESS password")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("unexpected VLESS path")
	}
	port := 443
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
	}
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid VLESS port")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.IsUnspecified() {
		return nil, errors.New("provider returned a placeholder; enable HWID sending in Happ for the authorized device")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errors.New("invalid VLESS query")
	}
	known := map[string]bool{}
	for _, key := range strings.Fields("encryption flow type security sni fp alpn pbk sid spx pqv allowInsecure insecure host path headerType serviceName authority mode packetEncoding pcs vcn") {
		known[key] = true
	}
	for key, values := range q {
		if !known[key] || len(values) != 1 {
			return nil, errors.New("unsupported or repeated VLESS parameter; use full Xray JSON")
		}
	}
	value := func(key, fallback string) string {
		if v, ok := q[key]; ok {
			return v[0]
		}
		return fallback
	}
	user := Object{"id": u.User.Username(), "encryption": value("encryption", "none")}
	if q.Get("flow") != "" {
		user["flow"] = q.Get("flow")
	}
	network := value("type", "tcp")
	if network == "websocket" {
		network = "ws"
	}
	if !map[string]bool{"tcp": true, "raw": true, "ws": true, "grpc": true, "httpupgrade": true, "xhttp": true}[network] {
		return nil, errors.New("unsupported VLESS transport; use full Xray JSON")
	}
	security := value("security", "none")
	if security != "tls" && (q.Has("pcs") || q.Has("vcn")) {
		return nil, errors.New("certificate pin parameters require TLS")
	}
	stream := Object{"network": network, "security": security}
	switch security {
	case "reality":
		if q.Get("pbk") == "" || q.Get("sni") == "" {
			return nil, errors.New("REALITY requires a public key and SNI")
		}
		reality := Object{"serverName": q.Get("sni"), "fingerprint": value("fp", "chrome"), "publicKey": q.Get("pbk"), "shortId": value("sid", ""), "spiderX": value("spx", "/")}
		if q.Get("pqv") != "" {
			reality["mldsa65Verify"] = q.Get("pqv")
		}
		stream["realitySettings"] = reality
	case "tls":
		tls, err := uriTLS(q, u.Hostname())
		if err != nil {
			return nil, err
		}
		stream["tlsSettings"] = tls
	case "none":
	default:
		return nil, errors.New("unsupported transport security")
	}
	switch network {
	case "ws", "httpupgrade":
		t := Object{"path": value("path", "/")}
		if q.Get("host") != "" {
			if network == "ws" {
				t["headers"] = Object{"Host": q.Get("host")}
			} else {
				t["host"] = q.Get("host")
			}
		}
		stream[network+"Settings"] = t
	case "grpc":
		mode := value("mode", "gun")
		if mode != "gun" && mode != "multi" {
			return nil, errors.New("unsupported gRPC mode")
		}
		t := Object{"serviceName": value("serviceName", ""), "multiMode": mode == "multi"}
		if q.Get("authority") != "" {
			t["authority"] = q.Get("authority")
		}
		stream["grpcSettings"] = t
	case "xhttp":
		t := Object{"path": value("path", "/"), "mode": value("mode", "auto")}
		if q.Get("host") != "" {
			t["host"] = q.Get("host")
		}
		stream["xhttpSettings"] = t
	default:
		if value("headerType", "none") != "none" {
			if q.Get("headerType") != "http" {
				return nil, errors.New("unsupported TCP header")
			}
			request := Object{}
			if q.Get("host") != "" {
				request["headers"] = Object{"Host": strings.Split(q.Get("host"), ",")}
			}
			if q.Get("path") != "" {
				request["path"] = strings.Split(q.Get("path"), ",")
			}
			stream["tcpSettings"] = Object{"header": Object{"type": "http", "request": request}}
		}
	}
	settings := Object{"vnext": []any{Object{"address": u.Hostname(), "port": port, "users": []any{user}}}}
	if q.Get("packetEncoding") != "" {
		settings["packetEncoding"] = q.Get("packetEncoding")
	}
	remark := u.Fragment
	if remark == "" {
		remark = "VLESS connection"
	}
	return uriConnection(remark, Object{"tag": "proxy", "protocol": "vless", "settings": settings, "streamSettings": stream}), nil
}

func uriConnection(remark string, outbound Object) Object {
	return Object{"remarks": remark, "inbounds": []any{
		Object{"tag": "socks", "listen": "127.0.0.1", "port": 10808, "protocol": "socks", "settings": Object{"auth": "noauth", "udp": true},
			"sniffing": Object{"enabled": true, "destOverride": []string{"fakedns", "http", "tls", "quic"}, "routeOnly": true}},
		Object{"tag": "http", "listen": "127.0.0.1", "port": 10809, "protocol": "http"}},
		"outbounds": []any{outbound},
		"routing":   Object{"domainStrategy": "AsIs", "rules": []any{}}}
}

// Transform is atomic: an error on any entry returns no output.
func Transform(data []byte, exit Exit, hasRoutingHeader bool) ([]byte, int, error) {
	return TransformWithOptions(data, exit, hasRoutingHeader, TransformOptions{})
}

// TransformWithOptions parses the whole input, then composes only selected
// entries in their original order. Any selected entry failure remains atomic.
func TransformWithOptions(data []byte, exit Exit, hasRoutingHeader bool, options TransformOptions) ([]byte, int, error) {
	match, err := options.matcher()
	if err != nil {
		return nil, 0, err
	}
	configs, fullJSON, err := Parse(data)
	if err != nil {
		return nil, 0, err
	}
	if hasRoutingHeader && !fullJSON {
		return nil, 0, errors.New("provider supplies separate Happ routing; full Xray JSON is required to preserve it")
	}
	result := make([]Object, 0, len(configs))
	for _, c := range configs {
		if match != nil && !match(text(c["remarks"])) {
			continue
		}
		transformed, err := Compose(c, exit)
		if err != nil {
			return nil, 0, err
		}
		if options.AppendTitle != nil {
			transformed["remarks"] = options.AppendToTitle(text(c["remarks"]), exit)
		}
		options.applyInboundPorts(transformed)
		result = append(result, transformed)
	}
	if len(result) == 0 {
		return nil, 0, errors.New("no connections remain after filtering")
	}
	output, err := json.Marshal(result)
	if err != nil {
		return nil, 0, errors.New("could not encode transformed subscription")
	}
	return output, len(result), nil
}
