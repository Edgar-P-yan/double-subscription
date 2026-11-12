package chain

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// dnsPolicyInbound finds a safe application catch-all for a newly introduced
// Happ DNS adapter. Untagged built-in queries otherwise miss inboundTag-scoped
// provider rules and silently use the first outbound instead of its balancer.
// Explicit DNS tags/scripts/redirects are owned by the provider and left alone.
func dnsPolicyInbound(config Object, rules []Object, paid, paidBalancers map[string]bool) string {
	dns := object(config["dns"])
	if text(dns["tag"]) != "" || text(dns["script"]) != "" {
		return ""
	}
	if servers, ok := dns["servers"].([]any); ok {
		for _, server := range servers {
			if text(object(server)["tag"]) != "" {
				return ""
			}
		}
	}
	inbounds, err := objects(config["inbounds"])
	if err != nil {
		return ""
	}
	outbounds, _ := objects(config["outbounds"])
	protocols := map[string]string{}
	for _, out := range outbounds {
		protocols[text(out["tag"])] = text(out["protocol"])
	}
	for _, protocol := range []string{"socks", "http"} {
		for _, inbound := range inbounds {
			clientTag := text(inbound["tag"])
			if text(inbound["protocol"]) != protocol || clientTag == "" {
				continue
			}
			redirectsDNS := false
			for _, rule := range rules {
				if protocols[text(rule["outboundTag"])] != "dns" {
					continue
				}
				tags, e := stringsOf(rule["inboundTag"])
				if e != nil || len(tags) == 0 {
					redirectsDNS = true
					break
				}
				for _, tag := range tags {
					if tag == clientTag {
						redirectsDNS = true
					}
				}
			}
			if redirectsDNS {
				continue
			}
			for _, rule := range rules {
				if !paid[text(rule["outboundTag"])] && !paidBalancers[text(rule["balancerTag"])] {
					continue
				}
				unrestricted := true
				for key := range rule {
					switch key {
					case "type", "ruleTag", "inboundTag", "network", "outboundTag", "balancerTag":
					default:
						unrestricted = false
					}
				}
				if !unrestricted {
					continue
				}
				if network := text(rule["network"]); network != "" && network != "tcp,udp" && network != "udp,tcp" {
					continue
				}
				tags, e := stringsOf(rule["inboundTag"])
				if e != nil {
					continue
				}
				for _, tag := range tags {
					if tag == clientTag {
						return clientTag
					}
				}
			}
		}
	}
	return ""
}

// tcpDNS keeps resolver identities, FakeDNS, matching conditions and options;
// only ordinary UDP resolver addresses change to routed DNS-over-TCP. Existing
// DoH/TCP/local-mode servers remain exactly as supplied by the provider.
func tcpDNS(dns Object) error {
	if text(dns["script"]) != "" {
		return errors.New("TCP-only exits require a DNS configuration without custom scripts")
	}
	servers, ok := dns["servers"].([]any)
	if !ok {
		return errors.New("TCP-only exit requires an explicit DNS server list")
	}
	for i, server := range servers {
		switch v := server.(type) {
		case string:
			servers[i] = tcpDNSAddress(v, nil)
		case map[string]any:
			address := text(v["address"])
			if address == "" {
				return errors.New("invalid DNS server address")
			}
			v["address"] = tcpDNSAddress(address, v["port"])
		default:
			return errors.New("invalid DNS server configuration")
		}
	}
	return nil
}

func tcpDNSAddress(address string, port any) string {
	if address == "fakedns" || address == "localhost" || strings.Contains(address, "://") {
		return address
	}
	host := address
	if ip, err := netip.ParseAddr(address); err == nil {
		host = ip.String()
		if n, ok := port.(float64); ok {
			return "tcp://" + net.JoinHostPort(host, strconv.Itoa(int(n)))
		}
		if ip.Is6() {
			return "tcp://[" + host + "]"
		}
	} else if _, _, err := net.SplitHostPort(address); err != nil {
		if n, ok := port.(float64); ok {
			return "tcp://" + net.JoinHostPort(host, strconv.Itoa(int(n)))
		}
	}
	return "tcp://" + host
}
