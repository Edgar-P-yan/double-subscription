package chain

import (
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

func uriTLS(q url.Values, host string) (Object, error) {
	tls := Object{"serverName": host}
	if sni := q.Get("sni"); sni != "" {
		tls["serverName"] = sni
	}
	if fp := q.Get("fp"); fp != "" {
		tls["fingerprint"] = fp
	}
	if alpn := q.Get("alpn"); alpn != "" {
		tls["alpn"] = strings.Split(alpn, ",")
	}
	for _, key := range []string{"allowInsecure", "insecure"} {
		if values, ok := q[key]; ok {
			flag, err := strconv.ParseBool(values[0])
			if err != nil {
				return nil, errors.New("invalid TLS verification flag")
			}
			if previous, ok := tls["allowInsecure"]; ok && previous != flag {
				return nil, errors.New("conflicting TLS verification flags")
			}
			tls["allowInsecure"] = flag
		}
	}
	if q.Has("pcs") {
		var pins []string
		for _, value := range strings.Split(q.Get("pcs"), ",") {
			value = strings.ReplaceAll(strings.TrimSpace(value), ":", "")
			digest, err := hex.DecodeString(value)
			if err != nil || len(digest) != 32 {
				return nil, errors.New("invalid TLS certificate SHA-256 pin")
			}
			pins = append(pins, hex.EncodeToString(digest))
		}
		tls["pinnedPeerCertSha256"] = strings.Join(pins, ",")
		// A certificate pin is the verification authority. Do not emit the
		// removed allowInsecure=true field alongside a valid pin.
		delete(tls, "allowInsecure")
	}
	if q.Has("vcn") {
		if q.Get("vcn") == "" {
			return nil, errors.New("empty TLS certificate verification name")
		}
		tls["verifyPeerCertByName"] = q.Get("vcn")
	}
	return tls, nil
}
