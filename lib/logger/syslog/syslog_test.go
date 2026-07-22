package syslog

import (
	"context"
	"flag"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestFlagsUseCallerNamespace(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	if Supported {
		assert.NotNil(t, set.Lookup("level"))
	} else {
		assert.Nil(t, set.Lookup("level"))
	}
	assert.Nil(t, set.Lookup("syslog-level"))
}

type blockingCloser struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	closes  int
}

func (c *blockingCloser) Close() error {
	c.once.Do(func() {
		close(c.started)
		<-c.release
		c.closes++
	})
	return nil
}

func TestShutdownHonorsContextAndClosesOnce(t *testing.T) {
	closer := &blockingCloser{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	log := newLogger("test", zapcore.NewNopCore(), []io.Closer{closer})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, log.Shutdown(ctx), context.DeadlineExceeded)
	close(closer.release)
	require.NoError(t, log.Shutdown(context.Background()))
	assert.Equal(t, 1, closer.closes)
}
