package console

import (
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	loglevel "github.com/ccontavalli/enkit/lib/logger/level"
)

type Flags struct {
	Level string
	Quiet bool
}

func DefaultFlags() *Flags {
	return &Flags{Level: "warn"}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	flags.StringVar(&f.Level, prefix+"level", f.Level, "Minimum severity to log: debug, info, warn, or error")
	flags.BoolVar(&f.Quiet, prefix+"quiet", f.Quiet, "Log only errors")
	return f
}

func (f *Flags) Minimum() (logger.Priority, error) {
	minimum, err := loglevel.Parse(f.Level)
	if err != nil {
		return 0, err
	}
	if f.Quiet {
		return logger.ErrorPriority, nil
	}
	return minimum, nil
}

func FromFlags(flags *Flags) Modifier {
	return func(options *options) error {
		if flags == nil {
			return nil
		}
		minimum, err := flags.Minimum()
		if err != nil {
			return kflags.NewUsageErrorf("invalid console level: %w", err)
		}
		options.minimum = minimum
		return nil
	}
}
