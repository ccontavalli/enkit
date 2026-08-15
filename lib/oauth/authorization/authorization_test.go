package authorization

import (
	"context"
	"errors"
	"flag"
	"net/netip"
	"sync"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/oauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPolicyRules(t *testing.T) {
	policy, err := Compile(WithConfig(PolicyConfig{Rules: []string{
		"-email:blocked@example.com",
		"&domain:example.com",
		"+group:engineers",
	}}))
	require.NoError(t, err)

	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{
		Username: "blocked", Organization: "example.com", Groups: []string{"engineers"},
	}), ErrDenied)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{
		Username: "member", Organization: "EXAMPLE.COM", Groups: []string{"engineers"},
	}))
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{
		Username: "member", Organization: "other.test", Groups: []string{"engineers"},
	}), ErrDenied)
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{
		Username: "member", Organization: "example.com", Groups: []string{"guests"},
	}), ErrDenied)
}

func TestPolicyMatchesOrganizationAndEmailDomain(t *testing.T) {
	policy, err := Compile(WithConfig(PolicyConfig{Rules: []string{"+domain:example.com"}}))
	require.NoError(t, err)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Organization: "example.com"}))
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Id: "email:user@example.com"}))
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{Id: "user@example.com"}), ErrDenied)
}

func TestCompileValidatesPolicy(t *testing.T) {
	for _, config := range []PolicyConfig{
		{},
		{Rules: []string{""}},
		{Rules: []string{"+unknown:value"}},
		{Rules: []string{"+email:"}},
		{Rules: []string{"+email:@"}},
		{Rules: []string{"+domain:@"}},
	} {
		_, err := Compile(WithConfig(config))
		assert.Error(t, err)
	}
}

func TestPolicyReportsUsedMatchers(t *testing.T) {
	policy, err := Compile(WithConfig(PolicyConfig{Rules: []string{
		"alice",
		"+GROUP:operators",
	}}))
	require.NoError(t, err)

	assert.True(t, policy.UsesMatcher(MatcherUser))
	assert.True(t, policy.UsesMatcher(" group "))
	assert.False(t, policy.UsesMatcher(MatcherDomain))
	assert.False(t, (*Policy)(nil).UsesMatcher(MatcherUser))
}

func TestRegisterMatcherModifierCanBeAppliedConcurrently(t *testing.T) {
	modifier := RegisterMatcher(" PROJECT ", func(value string) (Matcher, error) {
		return func(context.Context, oauth.Identity) (bool, error) { return value == "enkit", nil }, nil
	})

	var wait sync.WaitGroup
	errors := make(chan error, 16)
	for range 16 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			policy, err := Compile(
				WithConfig(PolicyConfig{Rules: []string{"+project:enkit"}}),
				modifier,
			)
			if err == nil {
				err = policy.Authorize(context.Background(), oauth.Identity{})
			}
			errors <- err
		}()
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		assert.NoError(t, err)
	}
}

func TestModifiersApplyInOrderAndStopOnError(t *testing.T) {
	expected := errors.New("stop")
	lastApplied := false
	opts := &options{}
	err := (Modifiers{
		func(opts *options) error {
			opts.config.Rules = []string{"+user:alice"}
			return nil
		},
		func(*options) error { return expected },
		func(*options) error {
			lastApplied = true
			return nil
		},
	}).Apply(opts)

	assert.ErrorIs(t, err, expected)
	assert.Equal(t, []string{"+user:alice"}, opts.config.Rules)
	assert.False(t, lastApplied)
}

func TestFlagsRegisterRules(t *testing.T) {
	flags := DefaultFlags()
	set := flag.NewFlagSet("authorization", flag.ContinueOnError)
	flags.Register(&kflags.GoFlagSet{FlagSet: set}, "auth-")
	require.NoError(t, set.Parse([]string{
		"--auth-authorized=+group:staff",
		"--auth-authorized=-user:blocked",
	}))

	assert.Equal(t, []string{"+group:staff", "-user:blocked"}, flags.Rules)
	policy, err := Compile(WithFlags(flags))
	require.NoError(t, err)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))
}

func TestWithFlagsCopiesRules(t *testing.T) {
	flags := &Flags{Rules: []string{"+user:alice"}}
	modifier := WithFlags(flags)
	flags.Rules[0] = "+user:bob"

	policy, err := Compile(modifier)
	require.NoError(t, err)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Username: "alice"}))
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{Username: "bob"}), ErrDenied)
}

func TestWithConfigCopiesRules(t *testing.T) {
	config := PolicyConfig{Rules: []string{"+user:alice"}}
	modifier := WithConfig(config)
	config.Rules[0] = "+user:bob"

	policy, err := Compile(modifier)
	require.NoError(t, err)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Username: "alice"}))
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{Username: "bob"}), ErrDenied)
}

type destinationKey struct{}

func TestCustomMatcherControlsMissingContext(t *testing.T) {
	compileDestination := func(value string) (Matcher, error) {
		return func(ctx context.Context, _ oauth.Identity) (bool, error) {
			destination, ok := ctx.Value(destinationKey{}).(string)
			return ok && destination == value, nil
		}, nil
	}
	policy, err := Compile(
		WithConfig(PolicyConfig{Rules: []string{"+destination:database"}}),
		RegisterMatcher("destination", compileDestination),
	)
	require.NoError(t, err)

	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{}), ErrDenied)
	ctx := context.WithValue(context.Background(), destinationKey{}, "database")
	assert.NoError(t, policy.Authorize(ctx, oauth.Identity{}))
}

func TestMatcherErrorStopsEvaluation(t *testing.T) {
	expected := errors.New("database unavailable")
	policy, err := Compile(
		WithConfig(PolicyConfig{Rules: []string{"+database:staff", "+user:alice"}}),
		RegisterMatcher("database", func(string) (Matcher, error) {
			return func(context.Context, oauth.Identity) (bool, error) { return false, expected }, nil
		}),
	)
	require.NoError(t, err)
	assert.ErrorIs(t, policy.Authorize(context.Background(), oauth.Identity{Username: "alice"}), expected)
}

func TestClearMatchersAllowsSelectiveRegistration(t *testing.T) {
	policy, err := Compile(
		WithConfig(PolicyConfig{Rules: []string{"+group:staff"}}),
		ClearMatchers(),
		RegisterMatcher(MatcherGroup, CompileGroupMatcher),
	)
	require.NoError(t, err)
	assert.NoError(t, policy.Authorize(context.Background(), oauth.Identity{Groups: []string{"staff"}}))

	_, err = Compile(
		WithConfig(PolicyConfig{Rules: []string{"+user:alice"}}),
		ClearMatchers(),
		RegisterMatcher(MatcherGroup, CompileGroupMatcher),
	)
	assert.ErrorContains(t, err, `unknown matcher "user"`)
}

func TestRegisterMatcherRejectsDuplicatesAndInvalidNames(t *testing.T) {
	compiler := func(string) (Matcher, error) {
		return func(context.Context, oauth.Identity) (bool, error) { return true, nil }, nil
	}
	_, err := Compile(RegisterMatcher(MatcherUser, compiler))
	assert.ErrorContains(t, err, "already registered")
	_, err = Compile(RegisterMatcher("destination ip", compiler))
	assert.ErrorContains(t, err, "invalid matcher name")
	_, err = Compile(RegisterMatcher("destination", nil))
	assert.ErrorContains(t, err, `matcher "destination" has no compiler`)
}

func TestCompileRejectsNilMatcher(t *testing.T) {
	policy, err := Compile(
		WithConfig(PolicyConfig{Rules: []string{"+destination:database"}}),
		RegisterMatcher("destination", func(string) (Matcher, error) { return nil, nil }),
	)
	assert.Nil(t, policy)
	assert.ErrorContains(t, err, "compiler returned no matcher")
}

func TestAuthorizerFuncSupportsExternalImplementations(t *testing.T) {
	expected := errors.New("database unavailable")
	authorizer := AuthorizerFunc(func(context.Context, oauth.Identity) error { return expected })
	assert.ErrorIs(t, authorizer.Authorize(context.Background(), oauth.Identity{}), expected)
}

func TestDestinationContext(t *testing.T) {
	destination := Destination{
		Protocol: "tcp",
		Hostname: "database.example.test",
		IP:       netip.MustParseAddr("192.0.2.10"),
		Port:     5432,
	}
	_, found := GetDestination(context.Background())
	assert.False(t, found)
	got, found := GetDestination(SetDestination(context.Background(), destination))
	assert.True(t, found)
	assert.Equal(t, destination, got)
}

func TestDestinationMatchers(t *testing.T) {
	policy, err := Compile(
		WithConfig(PolicyConfig{Rules: []string{
			"&dest-protocol:tcp",
			"&dest-port:22",
			"&dest-domain:example.test",
			"&dest-ip:192.0.2.0/24",
			"+group:operators",
		}}),
		WithDestinationMatchers(),
	)
	require.NoError(t, err)

	identity := oauth.Identity{Groups: []string{"operators"}}
	ctx := SetDestination(context.Background(), Destination{
		Protocol: "TCP",
		Hostname: "host.EXAMPLE.test.",
		IP:       netip.MustParseAddr("192.0.2.10"),
		Port:     22,
	})
	assert.NoError(t, policy.Authorize(ctx, identity))
	assert.ErrorIs(t, policy.Authorize(
		SetDestination(ctx, Destination{
			Protocol: "tcp",
			Hostname: "other.test",
			IP:       netip.MustParseAddr("192.0.2.10"),
			Port:     22,
		}),
		identity,
	), ErrDenied)
	assert.ErrorContains(t, policy.Authorize(context.Background(), identity), "destination is unavailable")
}

func TestDestinationMatchersAreOptional(t *testing.T) {
	_, err := Compile(WithConfig(PolicyConfig{Rules: []string{"+dest-port:22"}}))
	assert.ErrorContains(t, err, `unknown matcher "dest-port"`)
}

func TestDestinationMatcherValidation(t *testing.T) {
	for _, rule := range []string{
		"+dest-ip:not-an-address",
		"+dest-domain:.",
		"+dest-port:0",
		"+dest-port:65536",
		"+dest-protocol:",
	} {
		_, err := Compile(
			WithConfig(PolicyConfig{Rules: []string{rule}}),
			WithDestinationMatchers(),
		)
		assert.Error(t, err, rule)
	}
}
