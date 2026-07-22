package file

import (
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	loglevel "github.com/ccontavalli/enkit/lib/logger/level"
)

const (
	defaultMaxSize    = 100
	defaultMaxBackups = 5
)

type Flags struct {
	Level      string
	Path       string
	MaxSize    int
	MaxBackups int
	MaxAge     int
	Compress   bool
}

func DefaultFlags() *Flags {
	return &Flags{
		Level:      "info",
		MaxSize:    defaultMaxSize,
		MaxBackups: defaultMaxBackups,
		Compress:   true,
	}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	flags.StringVar(&f.Level, prefix+"level", f.Level, "Minimum severity to log: debug, info, warn, or error")
	flags.StringVar(&f.Path, prefix+"path", f.Path, "File to write logs to; disabled when empty")
	flags.IntVar(&f.MaxSize, prefix+"max-size", f.MaxSize, "Maximum log file size in megabytes before rotation")
	flags.IntVar(&f.MaxBackups, prefix+"max-backups", f.MaxBackups, "Maximum number of rotated log files to retain")
	flags.IntVar(&f.MaxAge, prefix+"max-age", f.MaxAge, "Maximum number of days to retain rotated log files; zero disables age-based removal")
	flags.BoolVar(&f.Compress, prefix+"compress", f.Compress, "Compress rotated log files")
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
			return kflags.NewUsageErrorf("invalid file level: %w", err)
		}
		if flags.MaxSize <= 0 {
			return kflags.NewUsageErrorf("file-max-size must be positive")
		}
		if flags.MaxBackups < 0 {
			return kflags.NewUsageErrorf("file-max-backups cannot be negative")
		}
		if flags.MaxAge < 0 {
			return kflags.NewUsageErrorf("file-max-age cannot be negative")
		}
		options.path = flags.Path
		options.minimum = minimum
		options.maxSize = flags.MaxSize
		options.maxBackups = flags.MaxBackups
		options.maxAge = flags.MaxAge
		options.compress = flags.Compress
		return nil
	}
}
