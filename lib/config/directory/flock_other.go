//go:build !linux && !darwin

package directory

import "os"

const atomicPlatformSupported = false

func lockFile(file *os.File) error { return nil }
