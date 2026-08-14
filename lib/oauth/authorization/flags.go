package authorization

import "github.com/ccontavalli/enkit/lib/kflags"

// Flags exposes a declarative authorization policy on a command line.
type Flags struct {
	Rules []string
}

// DefaultFlags returns authorization flags with no rules.
func DefaultFlags() *Flags {
	return &Flags{}
}

// Register adds repeatable authorization rules to set. The caller controls the
// complete flag prefix.
func (flags *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringArrayVar(
		&flags.Rules,
		prefix+"authorized",
		flags.Rules,
		"Authorization rule; repeatable and evaluated in order.",
	)
	return flags
}

// WithFlags selects the policy represented by flags. Later configuration
// modifiers replace earlier ones.
func WithFlags(flags *Flags) Modifier {
	return WithConfig(PolicyConfig{Rules: flags.Rules})
}
