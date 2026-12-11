package chain

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxSelectBytes = 1024
const MaxAppendTitleBytes = 256

// TransformOptions applies to original subscription entries, not the generated
// exit suffix or individual outbounds inside a full Xray configuration.
type TransformOptions struct {
	// Select is a case-sensitive whole-name match; only '*' is special and
	// matches zero or more characters. Empty means no selection.
	Select string
	// Deselect excludes matching names using the same syntax as Select.
	// When both are set, keep Select matches except those matching Deselect.
	Deselect string
	// AppendTitle replaces the default generated suffix when set. An empty
	// value leaves the original connection and subscription names unchanged.
	AppendTitle *string
	// SocksInboundPort and HTTPInboundPort override the listen port of every
	// socks/http application inbound in a transformed entry. Zero leaves the
	// provider ports untouched; entries without a matching inbound are unchanged.
	SocksInboundPort int
	HTTPInboundPort  int
}

func (o TransformOptions) Validate() error {
	if o.AppendTitle != nil {
		if len(*o.AppendTitle) > MaxAppendTitleBytes || !utf8.ValidString(*o.AppendTitle) {
			return errors.New("invalid title suffix")
		}
		for _, char := range *o.AppendTitle {
			if unicode.IsControl(char) {
				return errors.New("invalid title suffix")
			}
		}
	}
	for _, port := range []int{o.SocksInboundPort, o.HTTPInboundPort} {
		if port < 0 || port > 65535 {
			return errors.New("invalid inbound port override")
		}
	}
	for _, pattern := range []string{o.Select, o.Deselect} {
		if len(pattern) > MaxSelectBytes || !utf8.ValidString(pattern) {
			return errors.New("invalid connection selection")
		}
		for _, char := range pattern {
			if unicode.IsControl(char) {
				return errors.New("invalid connection selection")
			}
		}
	}
	return nil
}

func (o TransformOptions) titleSuffix(exit Exit) string {
	if o.AppendTitle != nil {
		return *o.AppendTitle
	}
	return exit.Description()
}

func (o TransformOptions) AppendToTitle(original string, exit Exit) string {
	if suffix := o.titleSuffix(exit); suffix != "" {
		return original + " + " + suffix
	}
	return original
}

// matcher returns an order-independent keep predicate. Exclusion wins.
func (o TransformOptions) matcher() (func(string) bool, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	include, err := nameMatcher(o.Select)
	if err != nil {
		return nil, err
	}
	exclude, err := nameMatcher(o.Deselect)
	if err != nil {
		return nil, err
	}
	if include == nil && exclude == nil {
		return nil, nil
	}
	return func(name string) bool {
		return (include == nil || include(name)) && (exclude == nil || !exclude(name))
	}, nil
}

func nameMatcher(pattern string) (func(string) bool, error) {
	if pattern == "" {
		return nil, nil
	}
	if !strings.Contains(pattern, "*") {
		return func(name string) bool { return name == pattern }, nil
	}
	// Quote all other glob/regexp syntax. RE2 keeps matching bounded even for
	// untrusted wildcard patterns; dot also covers newlines in provider names.
	expression := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	match, err := regexp.Compile(expression)
	if err != nil {
		return nil, errors.New("invalid connection selection")
	}
	return match.MatchString, nil
}

// applyInboundPorts rewrites application inbound listen ports after Compose.
// Generated internal loopback hops are not part of "inbounds" and stay intact.
// No matching inbound means no change, per the option contract.
func (o TransformOptions) applyInboundPorts(config Object) {
	if o.SocksInboundPort == 0 && o.HTTPInboundPort == 0 {
		return
	}
	inbounds, err := objects(config["inbounds"])
	if err != nil {
		return
	}
	for _, inbound := range inbounds {
		switch text(inbound["protocol"]) {
		case "socks":
			if o.SocksInboundPort != 0 {
				inbound["port"] = o.SocksInboundPort
			}
		case "http":
			if o.HTTPInboundPort != 0 {
				inbound["port"] = o.HTTPInboundPort
			}
		}
	}
}
