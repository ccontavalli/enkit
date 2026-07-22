// Package lifecycle owns application policy for waiting on logger shutdown.
package lifecycle

import (
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
)

const defaultShutdownTimeout = 5 * time.Second

type Flags struct {
	ShutdownTimeout time.Duration
}

func DefaultFlags() *Flags {
	return &Flags{ShutdownTimeout: defaultShutdownTimeout}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	flags.DurationVar(&f.ShutdownTimeout, prefix+"shutdown-timeout", f.ShutdownTimeout, "Maximum time to wait for accepted log events and sink cleanup")
	return f
}

func (f *Flags) Validate() error {
	if f == nil || f.ShutdownTimeout <= 0 {
		return kflags.NewUsageErrorf("log shutdown timeout must be positive")
	}
	return nil
}
