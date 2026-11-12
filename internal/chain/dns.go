package chain

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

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
