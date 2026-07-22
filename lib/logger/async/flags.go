package async

import (
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
)

const (
	defaultQueueSize          = 4096
	defaultDropReportInterval = 30 * time.Second
)

type Flags struct {
	QueueSize          int
	DropReportInterval time.Duration
}

func DefaultFlags() *Flags {
	return &Flags{
		QueueSize:          defaultQueueSize,
		DropReportInterval: defaultDropReportInterval,
	}
}

func (f *Flags) Register(flags kflags.FlagSet, prefix string) *Flags {
	flags.IntVar(&f.QueueSize, prefix+"queue-size", f.QueueSize, "Number of messages buffered by each asynchronous logger")
	flags.DurationVar(&f.DropReportInterval, prefix+"drop-report-interval", f.DropReportInterval, "Minimum interval between asynchronous dropped-message warnings")
	return f
}

func FromFlags(flags *Flags) Modifier {
	return func(options *options) error {
		if flags == nil {
			return nil
		}
		options.queueSize = flags.QueueSize
		options.dropReportInterval = flags.DropReportInterval
		return nil
	}
}
