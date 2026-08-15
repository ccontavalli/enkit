package authbackend

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type TargetPolicy struct {
	DefaultTarget        string
	AllowRelativeTargets bool
	AllowedRegexps       []*regexp.Regexp
}

func (p TargetPolicy) Resolve(target string) (string, error) {
	if target == "" {
		target = p.DefaultTarget
	}
	if target == "" {
		target = "/"
	}
	decoded, err := url.PathUnescape(target)
	if err != nil {
		return "", fmt.Errorf("decode target %q: %w", target, err)
	}
	networkPath := strings.HasPrefix(decoded, "//") ||
		strings.HasPrefix(decoded, `/\`)
	if p.AllowRelativeTargets && !networkPath &&
		strings.HasPrefix(decoded, "/") {
		return encodeURLControls(target), nil
	}
	for _, allowed := range p.AllowedRegexps {
		if allowed != nil && allowed.MatchString(decoded) {
			return encodeURLControls(target), nil
		}
	}
	return "", fmt.Errorf("target %q is not allowed", target)
}

func encodeURLControls(target string) string {
	var encoded strings.Builder
	for index := 0; index < len(target); index++ {
		value := target[index]
		if value < 0x20 || value == 0x7f {
			fmt.Fprintf(&encoded, "%%%02X", value)
			continue
		}
		encoded.WriteByte(value)
	}
	return encoded.String()
}
