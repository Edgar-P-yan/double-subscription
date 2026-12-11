package service

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
)

type subscriptionRoute struct {
	node       string
	inlineExit *chain.Exit
	source     *url.URL
	options    chain.TransformOptions
}

// All /HOP<number>/ tokens are reserved in v1, including unsupported future hops.
// Split the raw target before parsing any embedded URL or unescaping options.
var hopToken = regexp.MustCompile(`/HOP[0-9]+/`)

// ParseSource accepts both the original /<exit>/<source> routes and /v1/ routes.
// Embedded source escapes and queries are never form-decoded or path-unescaped.
func ParseSource(requestURI string) (string, *url.URL, error) {
	route, err := parseRoute(requestURI)
	if err != nil {
		return "", nil, err
	}
	return route.node, route.source, nil
}

func parseRoute(raw string) (subscriptionRoute, error) {
	if len(raw) > 16384 || !strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\r\n\t #") {
		return subscriptionRoute{}, errors.New("invalid subscription route")
	}
	if strings.HasPrefix(raw, "/v1/") {
		return parseV1Route(strings.TrimPrefix(raw, "/v1"))
	}
	node, source, ok := strings.Cut(strings.TrimPrefix(raw, "/"), "/")
	if !ok || !validExitSlug(node) {
		return subscriptionRoute{}, errors.New("unknown exit node or missing subscription URL")
	}
	u, err := parseSubscriptionURL(source)
	return subscriptionRoute{node: node, source: u}, err
}

func parseV1Route(raw string) (subscriptionRoute, error) {
	var route subscriptionRoute
	invalid := errors.New("invalid subscription route")
	first := hopToken.FindStringIndex(raw)
	if first == nil {
		return route, invalid
	}
	if prefix := raw[:first[0]]; prefix != "" {
		seen := map[string]bool{}
		for _, option := range strings.Split(strings.TrimPrefix(prefix, "/"), "/") {
			key, value, ok := strings.Cut(option, "=")
			if !ok || seen[key] || (value == "" && key != "append-title") {
				return route, invalid
			}
			switch key {
			case "append-title":
				title, err := url.PathUnescape(value)
				if err != nil {
					return route, invalid
				}
				route.options.AppendTitle = &title
				seen[key] = true
				continue
			case "select", "deselect":
			case "socksinbound", "httpinbound":
				if strings.TrimLeft(value, "0123456789") != "" {
					return route, invalid
				}
				port, err := strconv.Atoi(value)
				if err != nil || port < 1 || port > 65535 {
					return route, invalid
				}
				if key == "socksinbound" {
					route.options.SocksInboundPort = port
				} else {
					route.options.HTTPInboundPort = port
				}
				seen[key] = true
				continue
			default:
				return route, invalid
			}
			seen[key] = true
			// PathUnescape preserves literal '+'; QueryUnescape would not.
			pattern, err := url.PathUnescape(value)
			if err != nil || pattern == "" {
				return route, invalid
			}
			if key == "select" {
				route.options.Select = pattern
			} else {
				route.options.Deselect = pattern
			}
		}
	}
	if err := route.options.Validate(); err != nil {
		return route, invalid
	}
	raw = raw[first[0]:]
	seen := map[string]bool{}
	var source string
	for raw != "" {
		marker := hopToken.FindStringIndex(raw)
		if marker == nil || marker[0] != 0 {
			return route, invalid
		}
		hop := raw[1 : marker[1]-1]
		if (hop != "HOP1" && hop != "HOP2") || seen[hop] {
			return route, invalid
		}
		seen[hop] = true
		// Retain the marker's final slash when scanning: adjacent markers
		// (/HOP1/HOP2/...) share that slash and represent an empty payload.
		boundary := raw[marker[1]-1:]
		payload := boundary[1:]
		value := payload
		raw = ""
		if next := hopToken.FindStringIndex(boundary); next != nil {
			if next[0] == 0 {
				return route, invalid
			}
			value, raw = boundary[1:next[0]], boundary[next[0]:]
		}
		if value == "" {
			return route, invalid
		}
		if hop == "HOP1" {
			source = value
		} else {
			if strings.HasPrefix(value, "socks://") {
				exit, err := parseSocksExit(value)
				if err != nil {
					return route, invalid
				}
				route.node, route.inlineExit = "socks-url", &exit
			} else {
				if !validExitSlug(value) {
					return route, invalid
				}
				route.node = value
			}
		}
	}
	if !seen["HOP1"] || !seen["HOP2"] {
		return route, invalid
	}
	u, err := parseSubscriptionURL(source)
	route.source = u
	return route, err
}

func parseSocksExit(raw string) (chain.Exit, error) {
	invalid := errors.New("invalid SOCKS exit")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "socks" || u.Opaque != "" || u.Hostname() == "" ||
		u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(u.Host, "\\%") {
		return chain.Exit{}, invalid
	}
	portText := u.Port()
	if portText == "" || strings.TrimLeft(portText, "0123456789") != "" {
		return chain.Exit{}, invalid
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return chain.Exit{}, invalid
	}
	server := chain.Object{"address": u.Hostname(), "port": port}
	if u.User != nil {
		user := u.User.Username()
		password, hasPassword := u.User.Password()
		if user == "" || !hasPassword || !utf8.ValidString(user) || !utf8.ValidString(password) {
			return chain.Exit{}, invalid
		}
		for _, char := range user + password {
			if unicode.IsControl(char) {
				return chain.Exit{}, invalid
			}
		}
		server["users"] = []any{chain.Object{"user": user, "pass": password}}
	}
	return chain.Exit{Outbound: chain.Object{"protocol": "socks", "settings": chain.Object{"servers": []any{server}}},
		Name: "SOCKS", TCPOnly: true}, nil
}

func validExitSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 64 {
		return false
	}
	for i, char := range slug {
		if char >= 'a' && char <= 'z' {
			continue
		}
		if i > 0 && ((char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.') {
			continue
		}
		return false
	}
	return true
}

func parseSubscriptionURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("missing subscription URL")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") ||
		strings.ContainsAny(u.Host, "\\%") || strings.ContainsAny(raw, "\r\n\t ") || u.Path == "" || u.Path == "/" {
		return nil, errors.New("expected an HTTPS subscription URL without userinfo or fragment")
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "443" {
		u.Host = u.Hostname()
	}
	return u, nil
}
