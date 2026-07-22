//go:build windows
// +build windows

package syslog

import "github.com/ccontavalli/enkit/lib/logger"

const Supported = false

func New(name string, mods ...Modifier) (logger.Logger, error) {
	options := &options{minimum: logger.DebugPriority}
	if err := Modifiers(mods).Apply(options); err != nil {
		return nil, err
	}
	return nil, ErrUnsupported
}
