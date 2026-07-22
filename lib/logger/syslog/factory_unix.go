//go:build !windows
// +build !windows

package syslog

import (
	"errors"
	"fmt"
	"io"
	stdsyslog "log/syslog"

	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/tchap/zapext/zapsyslog"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const Supported = true

func New(name string, mods ...Modifier) (logger.Logger, error) {
	options := &options{minimum: logger.DebugPriority}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	cores := make([]zapcore.Core, 0, 4)
	closers := make([]io.Closer, 0, 4)
	var openErr error
	for _, level := range []struct {
		syslog stdsyslog.Priority
		zap    zapcore.Level
		log    logger.Priority
	}{
		{syslog: stdsyslog.LOG_INFO, zap: zapcore.InfoLevel, log: logger.InfoPriority},
		{syslog: stdsyslog.LOG_ERR, zap: zapcore.ErrorLevel, log: logger.ErrorPriority},
		{syslog: stdsyslog.LOG_WARNING, zap: zapcore.WarnLevel, log: logger.WarnPriority},
		{syslog: stdsyslog.LOG_DEBUG, zap: zapcore.DebugLevel, log: logger.DebugPriority},
	} {
		if level.log < options.minimum {
			continue
		}
		writer, err := stdsyslog.New(level.syslog|stdsyslog.LOG_USER, name)
		if err != nil {
			openErr = errors.Join(openErr, err)
			continue
		}
		encoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
		core := zapsyslog.NewCore(zap.LevelEnablerFunc(func(candidate zapcore.Level) bool {
			return candidate == level.zap
		}), encoder, writer)
		cores = append(cores, core)
		closers = append(closers, writer)
	}
	if len(cores) == 0 {
		return nil, fmt.Errorf("could not initialize syslog: %w", openErr)
	}
	return newLogger(name, zapcore.NewTee(cores...), closers), nil
}
