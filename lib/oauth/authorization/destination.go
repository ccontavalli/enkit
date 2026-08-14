package authorization

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/ccontavalli/enkit/lib/oauth"
)

const (
	// MatcherDestinationIP matches an exact destination IP address or CIDR.
	MatcherDestinationIP = "dest-ip"
	// MatcherDestinationDomain matches a destination domain and its subdomains.
	MatcherDestinationDomain = "dest-domain"
	// MatcherDestinationPort matches an exact destination port.
	MatcherDestinationPort = "dest-port"
	// MatcherDestinationProtocol matches a destination protocol.
	MatcherDestinationProtocol = "dest-protocol"
)

// Destination describes a concrete network destination available to an
// authorization matcher. Hostname is the requested or configured host, while
// IP is one address selected or considered by the caller.
type Destination struct {
	Protocol string
	Hostname string
	IP       netip.Addr
	Port     uint16
}

type destinationContextKey struct{}

// SetDestination returns a context containing destination.
func SetDestination(ctx context.Context, destination Destination) context.Context {
	return context.WithValue(ctx, destinationContextKey{}, destination)
}

// GetDestination returns the destination made available to authorization
// matchers, if any.
func GetDestination(ctx context.Context) (Destination, bool) {
	destination, found := ctx.Value(destinationContextKey{}).(Destination)
	return destination, found
}

// WithDestinationMatchers adds the optional dest-ip, dest-domain, dest-port,
// and dest-protocol matchers. Callers must use SetDestination before
// authorizing a request with a policy that uses one of these matchers.
func WithDestinationMatchers() Modifier {
	return func(options *options) error {
		return Modifiers{
			RegisterMatcher(MatcherDestinationIP, CompileDestinationIPMatcher),
			RegisterMatcher(MatcherDestinationDomain, CompileDestinationDomainMatcher),
			RegisterMatcher(MatcherDestinationPort, CompileDestinationPortMatcher),
			RegisterMatcher(MatcherDestinationProtocol, CompileDestinationProtocolMatcher),
		}.Apply(options)
	}
}

// CompileDestinationIPMatcher matches an exact destination IP address or a
// CIDR prefix. IPv4-mapped IPv6 addresses are treated as IPv4 addresses.
func CompileDestinationIPMatcher(value string) (Matcher, error) {
	value = strings.TrimSpace(value)
	if address, err := netip.ParseAddr(value); err == nil {
		address = address.Unmap()
		return func(ctx context.Context, _ oauth.Identity) (bool, error) {
			destination, err := destinationFromContext(ctx)
			if err != nil {
				return false, err
			}
			if !destination.IP.IsValid() {
				return false, fmt.Errorf("destination IP is unavailable")
			}
			return destination.IP.Unmap() == address, nil
		}, nil
	}

	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		return nil, fmt.Errorf("expected an IP address or CIDR prefix: %w", err)
	}
	prefix = prefix.Masked()
	return func(ctx context.Context, _ oauth.Identity) (bool, error) {
		destination, err := destinationFromContext(ctx)
		if err != nil {
			return false, err
		}
		if !destination.IP.IsValid() {
			return false, fmt.Errorf("destination IP is unavailable")
		}
		return prefix.Contains(destination.IP.Unmap()), nil
	}, nil
}

// CompileDestinationDomainMatcher matches a destination domain and all its
// subdomains without regard to case or a trailing dot.
func CompileDestinationDomainMatcher(value string) (Matcher, error) {
	domain := canonicalDestinationDomain(value)
	if domain == "" {
		return nil, fmt.Errorf("destination domain cannot be empty")
	}
	return func(ctx context.Context, _ oauth.Identity) (bool, error) {
		destination, err := destinationFromContext(ctx)
		if err != nil {
			return false, err
		}
		hostname := canonicalDestinationDomain(destination.Hostname)
		if hostname == "" {
			return false, fmt.Errorf("destination domain is unavailable")
		}
		return hostname == domain || strings.HasSuffix(hostname, "."+domain), nil
	}, nil
}

// CompileDestinationPortMatcher matches a destination port from 1 through
// 65535.
func CompileDestinationPortMatcher(value string) (Matcher, error) {
	parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 16)
	if err != nil || parsed == 0 {
		return nil, fmt.Errorf("destination port must be an integer from 1 through 65535")
	}
	port := uint16(parsed)
	return func(ctx context.Context, _ oauth.Identity) (bool, error) {
		destination, err := destinationFromContext(ctx)
		if err != nil {
			return false, err
		}
		if destination.Port == 0 {
			return false, fmt.Errorf("destination port is unavailable")
		}
		return destination.Port == port, nil
	}, nil
}

// CompileDestinationProtocolMatcher matches a destination protocol without
// regard to case.
func CompileDestinationProtocolMatcher(value string) (Matcher, error) {
	protocol := strings.TrimSpace(value)
	if protocol == "" {
		return nil, fmt.Errorf("destination protocol cannot be empty")
	}
	return func(ctx context.Context, _ oauth.Identity) (bool, error) {
		destination, err := destinationFromContext(ctx)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(destination.Protocol) == "" {
			return false, fmt.Errorf("destination protocol is unavailable")
		}
		return strings.EqualFold(destination.Protocol, protocol), nil
	}, nil
}

func destinationFromContext(ctx context.Context) (Destination, error) {
	destination, found := GetDestination(ctx)
	if !found {
		return Destination{}, fmt.Errorf("destination is unavailable")
	}
	return destination, nil
}

func canonicalDestinationDomain(value string) string {
	return strings.Trim(strings.ToLower(strings.TrimSpace(value)), ".")
}
