// Package authorization decides whether authenticated OAuth identities may
// access a resource.
//
// Compile builds an Authorizer from modifiers such as WithConfig and WithFlags.
// Each configured rule has an optional effect followed by a matcher and value:
//
//	[+|-|&][user|email|domain|group]:value
//
// Rules are evaluated in order. Their effects control evaluation as follows:
//
//   - "+" allows a matching identity immediately. A non-match continues to the
//     next rule.
//   - "-" denies a matching identity immediately. A non-match continues to the
//     next rule.
//   - "&" denies a non-matching identity immediately. A match continues to the
//     next rule, so "&" can require a condition but can never allow an identity
//     by itself.
//
// Reaching the end of the rules without matching a "+" rule denies the
// identity. Thus every successful path through a policy must eventually match
// a "+" rule. A rule without an effect is a "+" rule, and a value without a
// matcher is a user name. For example:
//
//	-domain:contractors.example
//	&domain:example.com
//	+group:administrators
//	+alice
//
// This denies contractor identities, requires every remaining identity to
// belong to example.com, and then allows administrators or the user alice.
//
// Custom matchers registered with RegisterMatcher receive the authorization
// context and decide how to handle missing application-specific facts. Network
// services can opt into the matchers provided by WithDestinationMatchers and
// supply their inputs with SetDestination.
//
// Policy implements Authorizer. Applications whose policy lives in a database
// or external service can implement Authorizer directly or adapt a function
// with AuthorizerFunc.
package authorization

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/ccontavalli/enkit/lib/oauth"
)

// ErrDenied indicates that an identity did not satisfy an authorization
// policy.
var ErrDenied = errors.New("identity is not authorized")

// Authorizer decides whether an authenticated identity is allowed. It returns
// nil to allow access, ErrDenied for a conclusive denial, and another error
// when authorization could not be determined. Implementations may consult
// static rules, databases, or external services.
type Authorizer interface {
	Authorize(context.Context, oauth.Identity) error
}

// AuthorizerFunc adapts a function to the Authorizer interface.
type AuthorizerFunc func(context.Context, oauth.Identity) error

func (f AuthorizerFunc) Authorize(ctx context.Context, identity oauth.Identity) error {
	return f(ctx, identity)
}

// PolicyConfig contains an ordered rule list. A "+" match allows immediately,
// a "-" match denies immediately, and an "&" non-match denies immediately.
// Evaluation that reaches the end of the list also denies access.
type PolicyConfig struct {
	Rules []string `json:"rules,omitempty" yaml:"rules,omitempty" toml:"rules,omitempty"`
}

// Matcher determines whether an OAuth identity satisfies a rule. A false
// result is a normal non-match; an error stops policy evaluation.
type Matcher func(context.Context, oauth.Identity) (bool, error)

// MatcherCompiler validates one rule value and constructs its immutable
// request-time matcher.
type MatcherCompiler func(value string) (Matcher, error)

type matcherRegistry map[string]MatcherCompiler

const (
	// MatcherUser matches the identity username.
	MatcherUser = "user"
	// MatcherEmail matches the identity's canonical email address.
	MatcherEmail = "email"
	// MatcherDomain matches the identity organization or email domain.
	MatcherDomain = "domain"
	// MatcherGroup matches one identity group.
	MatcherGroup = "group"
)

type options struct {
	config   PolicyConfig
	matchers matcherRegistry
}

// Modifier changes policy compilation options.
type Modifier func(*options) error

// Modifiers is an ordered collection of policy compilation modifiers.
type Modifiers []Modifier

// Apply applies each modifier in order, stopping at the first error.
func (modifiers Modifiers) Apply(options *options) error {
	for _, modifier := range modifiers {
		if err := modifier(options); err != nil {
			return err
		}
	}
	return nil
}

// WithConfig selects a declarative policy configuration. Later configuration
// modifiers replace earlier ones.
func WithConfig(config PolicyConfig) Modifier {
	config.Rules = append([]string(nil), config.Rules...)
	return func(options *options) error {
		options.config = config
		return nil
	}
}

// ClearMatchers removes every registered matcher. RegisterMatcher modifiers
// applied afterward can build a deliberately restricted matcher set.
func ClearMatchers() Modifier {
	return func(options *options) error {
		options.matchers = matcherRegistry{}
		return nil
	}
}

// RegisterMatcher adds one matcher compiler to this policy compilation. The
// compiler must be non-nil and return a non-nil matcher when it succeeds.
func RegisterMatcher(kind string, compiler MatcherCompiler) Modifier {
	kind = normalizeMatcherKind(kind)
	return func(options *options) error {
		if !validMatcherKind(kind) {
			return fmt.Errorf("invalid matcher name %q", kind)
		}
		if compiler == nil {
			return fmt.Errorf("matcher %q has no compiler", kind)
		}
		if _, exists := options.matchers[kind]; exists {
			return fmt.Errorf("matcher %q is already registered", kind)
		}
		options.matchers[kind] = compiler
		return nil
	}
}

func defaultMatchers() matcherRegistry {
	return matcherRegistry{
		MatcherUser:   CompileUserMatcher,
		MatcherEmail:  CompileEmailMatcher,
		MatcherDomain: CompileDomainMatcher,
		MatcherGroup:  CompileGroupMatcher,
	}
}

type rule struct {
	effect  byte
	kind    string
	matcher Matcher
}

// Policy is an immutable, compiled list of authorization rules.
type Policy struct {
	rules []rule
}

// Compile applies modifiers, validates their policy and matcher registry, and
// returns an immutable Authorizer.
func Compile(modifiers ...Modifier) (*Policy, error) {
	options := &options{matchers: defaultMatchers()}
	if err := Modifiers(modifiers).Apply(options); err != nil {
		return nil, err
	}
	config := options.config
	if len(config.Rules) == 0 {
		return nil, fmt.Errorf("at least one rule is required")
	}
	policy := &Policy{}
	for _, value := range config.Rules {
		compiled, err := compileRule(value, options.matchers)
		if err != nil {
			return nil, err
		}
		policy.rules = append(policy.rules, compiled)
	}
	return policy, nil
}

func compileRule(value string, matchers matcherRegistry) (rule, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return rule{}, fmt.Errorf("authorization rule cannot be empty")
	}
	effect := byte('+')
	switch value[0] {
	case '+', '-', '&':
		effect = value[0]
		value = strings.TrimSpace(value[1:])
	}
	kind := MatcherUser
	if prefix, rest, found := strings.Cut(value, ":"); found {
		kind = normalizeMatcherKind(prefix)
		value = strings.TrimSpace(rest)
	}
	compiler, found := matchers[kind]
	if !found {
		return rule{}, fmt.Errorf("unknown matcher %q", kind)
	}
	if value == "" {
		return rule{}, fmt.Errorf("%s matcher value cannot be empty", kind)
	}
	matcher, err := compiler(value)
	if err != nil {
		return rule{}, fmt.Errorf("compile %s matcher: %w", kind, err)
	}
	if matcher == nil {
		return rule{}, fmt.Errorf("compile %s matcher: compiler returned no matcher", kind)
	}
	return rule{effect: effect, kind: kind, matcher: matcher}, nil
}

// UsesMatcher reports whether the compiled policy contains a rule using kind.
// Matcher names are compared using the same normalization as RegisterMatcher.
func (policy *Policy) UsesMatcher(kind string) bool {
	if policy == nil {
		return false
	}
	kind = normalizeMatcherKind(kind)
	for _, current := range policy.rules {
		if current.kind == kind {
			return true
		}
	}
	return false
}

// Authorize evaluates the policy against identity. It returns nil when an
// allow rule matches and ErrDenied when a deny rule matches, a required rule
// does not match, or evaluation reaches the end without allowing the identity.
func (policy *Policy) Authorize(ctx context.Context, identity oauth.Identity) error {
	if policy == nil {
		return ErrDenied
	}
	for _, current := range policy.rules {
		matched, err := current.matcher(ctx, identity)
		if err != nil {
			return fmt.Errorf("evaluate authorization rule: %w", err)
		}
		switch current.effect {
		case '+':
			if matched {
				return nil
			}
		case '-':
			if matched {
				return ErrDenied
			}
		case '&':
			if !matched {
				return ErrDenied
			}
		}
	}
	return ErrDenied
}

func normalizeMatcherKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func validMatcherKind(kind string) bool {
	if kind == "" {
		return false
	}
	for index, value := range kind {
		if unicode.IsLetter(value) || (index > 0 && unicode.IsDigit(value)) || (index > 0 && value == '-') {
			continue
		}
		return false
	}
	return true
}

// CompileUserMatcher matches an identity's case-sensitive username.
func CompileUserMatcher(value string) (Matcher, error) {
	return func(_ context.Context, identity oauth.Identity) (bool, error) {
		return identity.Username == value, nil
	}, nil
}

// CompileEmailMatcher matches an identity's canonical email address without
// regard to case.
func CompileEmailMatcher(value string) (Matcher, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "@")
	if value == "" {
		return nil, fmt.Errorf("email matcher value cannot be empty")
	}
	return func(_ context.Context, identity oauth.Identity) (bool, error) {
		return strings.EqualFold(identityEmail(identity), value), nil
	}, nil
}

// CompileDomainMatcher matches an identity's organization or email domain
// without regard to case.
func CompileDomainMatcher(value string) (Matcher, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "@")
	if value == "" {
		return nil, fmt.Errorf("domain matcher value cannot be empty")
	}
	return func(_ context.Context, identity oauth.Identity) (bool, error) {
		organization := strings.TrimPrefix(strings.TrimSpace(identity.Organization), "@")
		if organization != "" && strings.EqualFold(organization, value) {
			return true, nil
		}

		_, domain, found := strings.Cut(identityEmail(identity), "@")
		domain = strings.TrimPrefix(strings.TrimSpace(domain), "@")
		return found && domain != "" && strings.EqualFold(domain, value), nil
	}, nil
}

// CompileGroupMatcher matches one case-sensitive identity group.
func CompileGroupMatcher(value string) (Matcher, error) {
	return func(_ context.Context, identity oauth.Identity) (bool, error) {
		for _, group := range identity.Groups {
			if group == value {
				return true, nil
			}
		}
		return false, nil
	}, nil
}

func identityEmail(identity oauth.Identity) string {
	if identity.Username != "" && identity.Organization != "" {
		return strings.TrimSpace(identity.GlobalName())
	}
	if email, found := strings.CutPrefix(identity.Id, "email:"); found {
		return strings.TrimSpace(email)
	}
	return ""
}
