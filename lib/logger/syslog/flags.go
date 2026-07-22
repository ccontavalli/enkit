package syslog

import (
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	loglevel "github.com/ccontavalli/enkit/lib/logger/level"
)

type Flags struct {
	Level string
}

func DefaultFlags() *Flags {
	return &Flags{Level: "info"}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	if Supported {
		flags.StringVar(&f.Level, prefix+"level", f.Level, "Minimum severity to log: debug, info, warn, or error")
	}
	return f
}

func (f *Flags) Minimum() (logger.Priority, error) {
	return loglevel.Parse(f.Level)
}

func FromFlags(flags *Flags) Modifier {
	return func(options *options) error {
		if flags == nil {
			return nil
		}
		minimum, err := flags.Minimum()
		if err != nil {
			return kflags.NewUsageErrorf("invalid syslog level: %w", err)
		}
		options.minimum = minimum
		return nil
	}
}
