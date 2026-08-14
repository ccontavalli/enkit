package authorization_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/ccontavalli/enkit/lib/oauth/authorization"
)

func Example() {
	policy, err := authorization.Compile(authorization.WithConfig(authorization.PolicyConfig{Rules: []string{
		"-email:contractor@example.com",
		"&domain:example.com",
		"+group:administrators",
		"+user:alice",
	}}))
	if err != nil {
		panic(err)
	}

	identities := []oauth.Identity{
		{Username: "alice", Organization: "example.com"},
		{Username: "bob", Organization: "example.com", Groups: []string{"administrators"}},
		{Username: "mallory", Organization: "other.example", Groups: []string{"administrators"}},
		{Username: "contractor", Organization: "example.com", Groups: []string{"administrators"}},
	}
	for _, identity := range identities {
		allowed := policy.Authorize(context.Background(), identity) == nil
		fmt.Printf("%s: %t\n", identity.GlobalName(), allowed)
	}

	// Output:
	// alice@example.com: true
	// bob@example.com: true
	// mallory@other.example: false
	// contractor@example.com: false
}

func ExampleAuthorizerFunc() {
	authorizer := authorization.AuthorizerFunc(func(_ context.Context, identity oauth.Identity) error {
		if identity.Username != "alice" {
			return authorization.ErrDenied
		}
		return nil
	})

	fmt.Println(authorizer.Authorize(context.Background(), oauth.Identity{Username: "alice"}))
	fmt.Println(errors.Is(
		authorizer.Authorize(context.Background(), oauth.Identity{Username: "bob"}),
		authorization.ErrDenied,
	))

	// Output:
	// <nil>
	// true
}

type projectKey struct{}

func ExampleRegisterMatcher() {
	compileProject := func(value string) (authorization.Matcher, error) {
		return func(ctx context.Context, _ oauth.Identity) (bool, error) {
			project, available := ctx.Value(projectKey{}).(string)
			return available && project == value, nil
		}, nil
	}
	policy, err := authorization.Compile(
		authorization.WithConfig(authorization.PolicyConfig{
			Rules: []string{"&project:database", "+group:operators"},
		}),
		authorization.RegisterMatcher("project", compileProject),
	)
	if err != nil {
		panic(err)
	}

	identity := oauth.Identity{Groups: []string{"operators"}}
	ctx := context.WithValue(context.Background(), projectKey{}, "database")
	fmt.Println(policy.Authorize(ctx, identity))
	fmt.Println(errors.Is(policy.Authorize(context.Background(), identity), authorization.ErrDenied))

	// Output:
	// <nil>
	// true
}

func ExampleWithDestinationMatchers() {
	policy, err := authorization.Compile(
		authorization.WithConfig(authorization.PolicyConfig{Rules: []string{
			"&dest-domain:example.test",
			"&dest-port:22",
			"+group:operators",
		}}),
		authorization.WithDestinationMatchers(),
	)
	if err != nil {
		panic(err)
	}

	ctx := authorization.SetDestination(context.Background(), authorization.Destination{
		Protocol: "tcp",
		Hostname: "server.example.test",
		IP:       netip.MustParseAddr("192.0.2.10"),
		Port:     22,
	})
	identity := oauth.Identity{Groups: []string{"operators"}}
	fmt.Println(policy.Authorize(ctx, identity))

	// Output:
	// <nil>
}
