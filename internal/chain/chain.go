// Package chain transforms complete subscriptions without opening VPN sessions.
package chain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Object = map[string]any

// Exit describes the selected second hop. TCPOnly adapts DNS transport for
// existing SOCKS listeners that do not expose a usable UDP relay.
type Exit struct {
	Outbound Object
	Name     string
	TCPOnly  bool
}

func (e Exit) Description() string {
	return e.Name + " · YouTube/Telegram paid"
}

var paidProtocols = map[string]bool{
	"vless": true, "vmess": true, "trojan": true, "shadowsocks": true,
	"socks": true, "http": true, "hysteria": true, "wireguard": true, "masque": true,
}

func clone(value Object) Object {
	b, _ := json.Marshal(value)
	var result Object
	_ = json.Unmarshal(b, &result)
	return result
}

func object(value any) Object {
	result, _ := value.(map[string]any)
	return result
}

func text(value any) string { result, _ := value.(string); return result }

func objects(value any) ([]Object, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("expected an array of objects")
	}
	result := make([]Object, 0, len(list))
	for _, item := range list {
		v := object(item)
		if v == nil {
			return nil, errors.New("expected an array of objects")
		}
		result = append(result, v)
	}
	return result, nil
}

func stringsOf(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("expected a string array")
	}
	result := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errors.New("empty or invalid selector")
		}
		result = append(result, s)
	}
	return result, nil
}

func list(values []Object) []any {
	result := make([]any, len(values))
	for i, v := range values {
		result[i] = v
	}
	return result
}

func prefixed(tag string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(tag, p) {
			return true
		}
	}
	return false
}

// ValidateExit accepts one unchained VLESS/SOCKS outbound or a full connection.
// All error messages are static: input can contain bearer credentials.
func ValidateExit(data []byte) (Object, error) {
	var v Object
	if json.Unmarshal(data, &v) != nil || v == nil {
		return nil, errors.New("invalid exit JSON")
	}
	var candidates []Object
	if all, ok := v["outbounds"]; ok {
		outbounds, err := objects(all)
		if err != nil {
			return nil, errors.New("invalid exit outbounds")
		}
		for _, out := range outbounds {
			if protocol := text(out["protocol"]); protocol == "vless" || protocol == "socks" {
				candidates = append(candidates, out)
			}
		}
	} else {
		candidates = []Object{v}
	}
	if len(candidates) != 1 || (text(candidates[0]["protocol"]) != "vless" && text(candidates[0]["protocol"]) != "socks") {
		return nil, errors.New("exit must identify one VLESS or SOCKS outbound")
	}
	exit := candidates[0]
	if exit["proxySettings"] != nil || text(object(object(exit["streamSettings"])["sockopt"])["dialerProxy"]) != "" {
		return nil, errors.New("exit is already chained")
	}
	settings := object(exit["settings"])
	if len(settings) == 0 {
		return nil, errors.New("exit has no settings")
	}
	server := settings
	serverKey := "vnext"
	if text(exit["protocol"]) == "socks" {
		serverKey = "servers"
		if settings[serverKey] == nil {
			return nil, errors.New("SOCKS exit requires one server")
		}
	}
	if next, ok := settings[serverKey]; ok {
		servers, err := objects(next)
		if err != nil || len(servers) != 1 {
			return nil, errors.New("exit must identify one server")
		}
		server = servers[0]
	}
	port, validPort := server["port"].(float64)
	if text(server["address"]) == "" || !validPort || port < 1 || port > 65535 || port != float64(int(port)) {
		return nil, errors.New("invalid exit server")
	}
	return clone(exit), nil
}

type target struct{ kind, name string }

// Compose preserves original decisions, then splits only paid-proxied traffic:
// Telegram/YouTube -> the original paid target; everything else -> paid -> exit.
func Compose(original Object, exit Exit) (Object, error) {
	c := clone(original)
	if c["dns"] == nil {
		c["dns"] = Object{"servers": []any{"1.1.1.1", "8.8.8.8"}}
	}
	if exit.TCPOnly {
		if err := tcpDNS(object(c["dns"])); err != nil {
			return nil, err
		}
	}
	outbounds, err := objects(c["outbounds"])
	if err != nil || len(outbounds) == 0 {
		return nil, errors.New("connection has no outbounds")
	}
	byTag, paid := map[string]Object{}, map[string]bool{}
	used := map[string]bool{}
	for _, out := range outbounds {
		tag := text(out["tag"])
		if tag == "" || byTag[tag] != nil {
			return nil, errors.New("outbound tags must be nonempty and unique")
		}
		if strings.Contains(tag, "double_exit_") || strings.Contains(tag, "chain_exit_") {
			return nil, errors.New("subscription appears already transformed")
		}
		byTag[tag], used[tag] = out, true
		paid[tag] = paidProtocols[text(out["protocol"])]
	}
	routing := object(c["routing"])
	if routing == nil {
		routing = Object{}
		c["routing"] = routing
	}
	if routing["script"] != nil {
		return nil, errors.New("Lua routing is not supported")
	}
	rules := []Object{}
	if routing["rules"] != nil {
		rules, err = objects(routing["rules"])
		if err != nil {
			return nil, errors.New("invalid routing rules")
		}
	}
	balancers := []Object{}
	if routing["balancers"] != nil {
		balancers, err = objects(routing["balancers"])
		if err != nil {
			return nil, errors.New("invalid balancers")
		}
	}
	var prefixes []string
	paidBalancers, seen := map[string]bool{}, map[string]bool{}
	for _, b := range balancers {
		tag := text(b["tag"])
		if tag == "" || seen[tag] {
			return nil, errors.New("balancer tags must be nonempty and unique")
		}
		seen[tag], used[tag] = true, true
		selector, e := stringsOf(b["selector"])
		if e != nil {
			return nil, e
		}
		prefixes = append(prefixes, selector...)
		fallback := text(b["fallbackTag"])
		if fallback == "" {
			fallback = text(outbounds[0]["tag"])
		}
		hasPaid := paid[fallback]
		var selected []string
		for name := range byTag {
			if prefixed(name, selector) {
				selected = append(selected, name)
				hasPaid = hasPaid || paid[name]
			}
		}
		if hasPaid {
			if !paid[fallback] {
				return nil, errors.New("paid balancer has a non-proxy fallback")
			}
			for _, name := range selected {
				if !paid[name] {
					return nil, errors.New("balancer mixes proxy and bypass outbounds")
				}
			}
			paidBalancers[tag] = true
		}
	}
	for _, name := range []string{"observatory", "burstObservatory"} {
		selector, e := stringsOf(object(c[name])["subjectSelector"])
		if e != nil {
			return nil, e
		}
		prefixes = append(prefixes, selector...)
	}
	dnsClientTag := dnsPolicyInbound(c, rules, paid, paidBalancers)
	if inbounds, e := objects(c["inbounds"]); e == nil {
		for _, in := range inbounds {
			used[text(in["tag"])] = true
		}
	}
	for _, r := range rules {
		used[text(r["ruleTag"])] = true
	}
	used[text(object(c["dns"])["tag"])] = true
	namespace := ""
	for _, char := range "_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789~-" {
		candidate := string(char) + "double_"
		conflict := prefixed(candidate, prefixes)
		for name := range byTag {
			conflict = conflict || strings.HasPrefix(name, candidate)
		}
		if !conflict {
			namespace = candidate
			break
		}
	}
	if namespace == "" {
		return nil, errors.New("cannot allocate tags outside provider selectors")
	}
	allocate := func(label string) string {
		for i := len(used); ; i++ {
			tag := fmt.Sprintf("%s%s%d", namespace, label, i)
			if !used[tag] {
				used[tag] = true
				return tag
			}
		}
	}
	dnsTag := allocate("dns_")
	var internal, additions []Object
	wrappers := map[target]string{}
	wrap := func(t target) string {
		if existing := wrappers[t]; existing != "" {
			return existing
		}
		dialer := t.name
		if t.kind == "balancerTag" {
			hop := allocate("dial_in_")
			dialer = allocate("dial_")
			additions = append(additions, Object{"tag": dialer, "protocol": "loopback", "settings": Object{"inboundTag": hop}})
			internal = append(internal, Object{"type": "field", "inboundTag": []string{hop}, "balancerTag": t.name, "ruleTag": allocate("dial_rule_")})
		}
		exitCopy := clone(exit.Outbound)
		exitTag := allocate("exit_")
		exitCopy["tag"] = exitTag
		stream := object(exitCopy["streamSettings"])
		if stream == nil {
			stream = Object{}
			exitCopy["streamSettings"] = stream
		}
		sockopt := object(stream["sockopt"])
		if sockopt == nil {
			sockopt = Object{}
			stream["sockopt"] = sockopt
		}
		sockopt["dialerProxy"] = dialer
		additions = append(additions, exitCopy)
		appHop, destination := allocate("app_in_"), allocate("app_")
		additions = append(additions, Object{"tag": destination, "protocol": "loopback", "settings": Object{
			"inboundTag": appHop, "sniffing": Object{"enabled": true, "destOverride": []string{"fakedns", "http", "tls", "quic"}, "routeOnly": true}}})
		if exit.TCPOnly {
			// Classify after the original policy, so explicit DNS bypass/blocks
			// retain precedence. Built-in resolvers use TCP for these exits.
			internal = append(internal, Object{"type": "field", "inboundTag": []string{appHop}, "network": "udp", "port": "53", "outboundTag": dnsTag, "ruleTag": allocate("tcp_dns_")})
		}
		for _, match := range []struct {
			field, label string
			values       []string
		}{
			{"domain", "youtube_", youtubeDomains}, {"domain", "telegram_domain_", telegram.Domains}, {"ip", "telegram_ip_", telegram.IPs},
		} {
			internal = append(internal, Object{"type": "field", "inboundTag": []string{appHop}, match.field: match.values,
				t.kind: t.name, "ruleTag": allocate(match.label)})
		}
		internal = append(internal, Object{"type": "field", "inboundTag": []string{appHop}, "outboundTag": exitTag, "ruleTag": allocate("other_")})
		wrappers[t] = destination
		return destination
	}
	for _, rule := range rules {
		out, bal := text(rule["outboundTag"]), text(rule["balancerTag"])
		if out != "" && bal != "" {
			return nil, errors.New("ambiguous routing target")
		}
		var t target
		if paid[out] {
			t = target{"outboundTag", out}
		} else if paidBalancers[bal] {
			t = target{"balancerTag", bal}
		}
		if t.name != "" {
			delete(rule, t.kind)
			rule["outboundTag"] = wrap(t)
		}
	}
	if first := text(outbounds[0]["tag"]); paid[first] {
		rules = append(rules, Object{"type": "field", "network": "tcp,udp", "outboundTag": wrap(target{"outboundTag", first}), "ruleTag": allocate("default_")})
	}
	if len(wrappers) == 0 {
		return nil, errors.New("no paid-proxy routes to transform")
	}
	additions = append(additions, Object{"tag": dnsTag, "protocol": "dns", "settings": Object{}})
	leading := []Object{}
	if dnsClientTag != "" {
		policyTag, gateway := allocate("dns_policy_in_"), allocate("dns_policy_")
		object(c["dns"])["tag"] = policyTag
		additions = append(additions, Object{"tag": gateway, "protocol": "loopback", "settings": Object{"inboundTag": dnsClientTag}})
		// Never give DNS the actual app tag: DNS self-loop prevention would drop
		// real queries from that inbound. Use a unique tag and reenter the full
		// original policy, retaining earlier direct/block decisions as well.
		leading = append(leading, Object{"type": "field", "inboundTag": []string{policyTag}, "outboundTag": gateway, "ruleTag": allocate("dns_policy_rule_")})
	}
	leading = append(leading, Object{"type": "field", "ruleTag": allocate("happ_dns_"), "ip": []string{"240.1.1.1"},
		"port": "53", "network": "tcp,udp", "outboundTag": dnsTag})
	routing["rules"] = list(append(append(leading, internal...), rules...))
	c["outbounds"] = list(append(outbounds, additions...))
	c["remarks"] = text(c["remarks"]) + " + " + exit.Description()
	return c, nil
}
