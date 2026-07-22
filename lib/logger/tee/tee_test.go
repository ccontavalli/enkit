package tee

import (
	"context"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/stretchr/testify/require"
)

type blockingShutdownLogger struct {
	logger.Logger
	started chan struct{}
	release chan struct{}
}

func (l *blockingShutdownLogger) Shutdown(ctx context.Context) error {
	close(l.started)
	select {
	case <-l.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestLoggerStartsAllChildShutdownsBeforeWaiting(t *testing.T) {
	primary := &blockingShutdownLogger{
		Logger:  logger.Nil,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	secondary := &blockingShutdownLogger{
		Logger:  logger.Nil,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	done := make(chan error, 1)
	go func() {
		done <- New(primary, secondary).Shutdown(context.Background())
	}()

	for name, started := range map[string]<-chan struct{}{
		"primary":   primary.started,
		"secondary": secondary.started,
	} {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(primary.release)
			close(secondary.release)
			require.FailNowf(t, "shutdown did not start", "%s shutdown did not start", name)
		}
	}
	close(primary.release)
	close(secondary.release)
	require.NoError(t, <-done)
}
