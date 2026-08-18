package nasshp

import (
	"context"
	"net"
	"net/netip"

	"github.com/ccontavalli/enkit/lib/oauth/authorization"
)

type authorizerContextKey struct{}

// SetAuthorizer selects the route authorizer for one NASSH request.
func SetAuthorizer(ctx context.Context, authorizer authorization.Authorizer) context.Context {
	return context.WithValue(ctx, authorizerContextKey{}, authorizer)
}

// GetAuthorizer returns the route authorizer selected for a NASSH request.
func GetAuthorizer(ctx context.Context) authorization.Authorizer {
	authorizer, _ := ctx.Value(authorizerContextKey{}).(authorization.Authorizer)
	return authorizer
}

func destinationAddress(ip net.IP) (netip.Addr, bool) {
	address, found := netip.AddrFromSlice(ip)
	if !found {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}
