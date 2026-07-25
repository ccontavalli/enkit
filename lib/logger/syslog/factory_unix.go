//go:build !windows
// +build !windows

package syslog

import (
	"fmt"
	stdsyslog "log/syslog"

	"github.com/ccontavalli/enkit/lib/logger"
)

const Supported = true

func New(name string, mods ...Modifier) (logger.Logger, error) {
	options := &options{minimum: logger.DebugPriority}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	writer, err := stdsyslog.New(stdsyslog.LOG_USER|stdsyslog.LOG_INFO, name)
	if err != nil {
		return nil, fmt.Errorf("could not initialize syslog: %w", err)
	}
	return newLogger(options.minimum, writer), nil
}
