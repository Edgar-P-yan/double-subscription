package chain

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
)

// Hysteria2's proxy settings and QUIC authentication belong to separate Xray
// protocol/transport objects. Unsupported obfuscation/hopping is never dropped.
func parseHysteria2(uri string) (Object, error) {
	u, err := url.Parse(uri)
	if err != nil || (u.Scheme != "hysteria2" && u.Scheme != "hy2") ||
		u.User == nil || u.User.String() == "" || u.Hostname() == "" {
		return nil, errors.New("invalid Hysteria2 link")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("unexpected Hysteria2 path")
	}
	port := 443
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
	}
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid Hysteria2 port")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.IsUnspecified() {
		return nil, errors.New("provider returned a placeholder; enable HWID sending in Happ for the authorized device")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errors.New("invalid Hysteria2 query")
	}
	for key, values := range q {
		if len(values) != 1 || (key != "sni" && key != "alpn" && key != "insecure" && key != "pcs" && key != "pinSHA256") {
			return nil, errors.New("unsupported or repeated Hysteria2 parameter; use full Xray JSON")
		}
	}
	if q.Has("pinSHA256") {
		if q.Has("pcs") {
			return nil, errors.New("conflicting Hysteria2 certificate pins")
		}
		q.Set("pcs", q.Get("pinSHA256"))
	}
	tls, err := uriTLS(q, u.Hostname())
	if err != nil {
		return nil, err
	}
	auth := u.User.Username()
	if password, ok := u.User.Password(); ok {
		auth += ":" + password
	}
	remark := u.Fragment
	if remark == "" {
		remark = "Hysteria2 connection"
	}
	return uriConnection(remark, Object{"tag": "proxy", "protocol": "hysteria",
		"settings": Object{"version": 2, "address": u.Hostname(), "port": port},
		"streamSettings": Object{"network": "hysteria", "security": "tls", "tlsSettings": tls,
			"hysteriaSettings": Object{"version": 2, "auth": auth}}}), nil
}
